#include <string.h>

#include "app.h"
#include "esp_event.h"
#include "esp_log.h"
#include "esp_netif.h"
#include "esp_task_wdt.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"
#include "freertos/task.h"
#include "nvs.h"
#include "nvs_flash.h"

static const char *TAG = "app";
static SemaphoreHandle_t s_lock;
static guard_t s_guard;

void app_lock(void) { xSemaphoreTakeRecursive(s_lock, portMAX_DELAY); }
void app_unlock(void) { xSemaphoreGiveRecursive(s_lock); }
guard_t *app_guard(void) { return &s_guard; }
uint32_t app_now_ms(void) { return (uint32_t)(esp_timer_get_time() / 1000); }

typedef struct {
    uint8_t channels;
    uint8_t failsafe[GUARD_MAX_CH];
    float trip_w[GUARD_MAX_CH];
} stored_cfg_t;

void app_save_config(const proto_config_t *c)
{
    stored_cfg_t s = {.channels = (uint8_t)c->channels};
    for (int i = 0; i < GUARD_MAX_CH; i++) {
        s.failsafe[i] = c->failsafe[i];
        s.trip_w[i] = c->trip_w[i];
    }
    nvs_handle_t h;
    if (nvs_open("gridnest", NVS_READWRITE, &h) != ESP_OK) return;
    stored_cfg_t old;
    size_t len = sizeof(old);
    if (nvs_get_blob(h, "guard", &old, &len) != ESP_OK || len != sizeof(old) || memcmp(&old, &s, sizeof(s))) {
        nvs_set_blob(h, "guard", &s, sizeof(s));
        nvs_commit(h);
    }
    nvs_close(h);
}

static void load_config(void)
{
    nvs_handle_t h;
    if (nvs_open("gridnest", NVS_READONLY, &h) != ESP_OK) return;
    stored_cfg_t s;
    size_t len = sizeof(s);
    if (nvs_get_blob(h, "guard", &s, &len) == ESP_OK && len == sizeof(s)) {
        bool fs[GUARD_MAX_CH];
        for (int i = 0; i < GUARD_MAX_CH; i++) fs[i] = s.failsafe[i];
        guard_set_config(&s_guard, s.channels, fs, s.trip_w);
        guard_init_failsafe_from_config(&s_guard);
        ESP_LOGI(TAG, "restored failsafe pattern for %d channels", s.channels);
    }
    nvs_close(h);
}

void app_sync_relays(void)
{
    app_lock();
    hw_relay_apply(s_guard.relay, s_guard.channels);
    app_unlock();
}

static void meter_task(void *arg)
{
    esp_task_wdt_add(NULL);
    proto_meter_t last[GUARD_MAX_CH] = {0};
    uint32_t published = 0;
    for (;;) {
        esp_task_wdt_reset();
        app_lock();
        int n = s_guard.channels;
        bool relay[GUARD_MAX_CH];
        memcpy(relay, s_guard.relay, sizeof(relay));
        app_unlock();
        for (int ch = 0; ch < n; ch++) {
            proto_meter_t m;
            if (!hw_meter_read(ch, relay[ch], &m)) continue;
            app_lock();
            bool tripped = guard_meter(&s_guard, ch, m.w);
            m.trip = s_guard.trip[ch];
            app_unlock();
            last[ch] = m;
            if (tripped) {
                ESP_LOGW(TAG, "ch%d tripped at %.0f W", ch, m.w);
                app_sync_relays();
                link_publish_channel_state(ch, false);
                link_publish_meter(ch, &m);
            }
        }
        uint32_t now = app_now_ms();
        if (now - published >= CONFIG_GRIDNEST_PUBLISH_PERIOD_MS && link_up()) {
            for (int ch = 0; ch < n; ch++) link_publish_meter(ch, &last[ch]);
            published = now;
        }
        vTaskDelay(pdMS_TO_TICKS(CONFIG_GRIDNEST_METER_PERIOD_MS));
    }
}

void app_main(void)
{
    esp_err_t err = nvs_flash_init();
    if (err == ESP_ERR_NVS_NO_FREE_PAGES || err == ESP_ERR_NVS_NEW_VERSION_FOUND) {
        ESP_ERROR_CHECK(nvs_flash_erase());
        err = nvs_flash_init();
    }
    ESP_ERROR_CHECK(err);
    ESP_ERROR_CHECK(esp_netif_init());
    ESP_ERROR_CHECK(esp_event_loop_create_default());

    s_lock = xSemaphoreCreateRecursiveMutex();
    settings_load();
    guard_init(&s_guard, CONFIG_GRIDNEST_CHANNELS, CONFIG_GRIDNEST_FAILSAFE_S * 1000, app_now_ms());
    load_config();
    hw_init();
    app_sync_relays();

    if (net_start() == ESP_OK) {
        link_start();
    }
    settings_console_start();
    xTaskCreate(meter_task, "meter", 4096, NULL, 5, NULL);

    esp_task_wdt_add(NULL);
    mains_t grid = {0}, gen = {0};
    uint32_t last_status = 0, last_source = 0, last_sense = app_now_ms();
    bool was_up = false;
    for (;;) {
        esp_task_wdt_reset();
        uint32_t now = app_now_ms();
        app_lock();
        bool changed = guard_tick(&s_guard, now);
        app_unlock();
        if (changed) {
            ESP_LOGW(TAG, "hub silent for %ds, failsafe pattern applied", CONFIG_GRIDNEST_FAILSAFE_S);
            app_sync_relays();
        }
        bool up = link_up();
        if (up && (!was_up || now - last_status >= 30000)) {
            link_publish_status();
            last_status = now;
        }
#ifdef CONFIG_GRIDNEST_SOURCE_SENSE
        if (now - last_sense >= 200) {
            bool c1 = mains_update(&grid, hw_sense_take(0));
            bool c2 = mains_update(&gen, hw_sense_take(1));
            last_sense = now;
            if (up && (c1 || c2 || !was_up || now - last_source >= 30000)) {
                link_publish_source(grid.present, gen.present);
                last_source = now;
            }
        }
#else
        (void)grid;
        (void)gen;
        (void)last_source;
        (void)last_sense;
#endif
        was_up = up;
        vTaskDelay(pdMS_TO_TICKS(100));
    }
}
