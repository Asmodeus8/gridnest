#include <stdlib.h>
#include <string.h>

#include "app.h"
#include "driver/gpio.h"
#include "esp_attr.h"
#include "esp_log.h"
#include "esp_random.h"
#include "freertos/FreeRTOS.h"
#include "pzem_port.h"

#ifdef CONFIG_GRIDNEST_RELAY_ACTIVE_LOW
#define RELAY_ACTIVE_LOW 1
#else
#define RELAY_ACTIVE_LOW 0
#endif

static const char *TAG = "hw";
static int s_relay_gpio[GUARD_MAX_CH];
static int s_relay_count;
static volatile uint32_t s_edges[2];

#if defined(CONFIG_GRIDNEST_SOURCE_SENSE) && !defined(CONFIG_GRIDNEST_METER_SIM)
static void IRAM_ATTR on_edge(void *arg)
{
    s_edges[(int)arg]++;
}
#endif

void hw_init(void)
{
    char gpios[] = CONFIG_GRIDNEST_RELAY_GPIOS;
    for (char *tok = strtok(gpios, ","); tok && s_relay_count < CONFIG_GRIDNEST_CHANNELS; tok = strtok(NULL, ",")) {
        int pin = atoi(tok);
        s_relay_gpio[s_relay_count++] = pin;
        gpio_reset_pin(pin);
        gpio_set_direction(pin, GPIO_MODE_OUTPUT);
        gpio_set_level(pin, RELAY_ACTIVE_LOW ? 1 : 0);
    }
    gpio_reset_pin(CONFIG_GRIDNEST_LED_GPIO);
    gpio_set_direction(CONFIG_GRIDNEST_LED_GPIO, GPIO_MODE_OUTPUT);

#ifndef CONFIG_GRIDNEST_METER_SIM
    pzem_port_init(CONFIG_GRIDNEST_PZEM_UART, CONFIG_GRIDNEST_PZEM_TX, CONFIG_GRIDNEST_PZEM_RX);
#endif

#ifdef CONFIG_GRIDNEST_SOURCE_SENSE
#ifndef CONFIG_GRIDNEST_METER_SIM
    const gpio_config_t in = {
        .pin_bit_mask = (1ULL << CONFIG_GRIDNEST_GRID_SENSE_GPIO) | (1ULL << CONFIG_GRIDNEST_GEN_SENSE_GPIO),
        .mode = GPIO_MODE_INPUT,
        .intr_type = GPIO_INTR_NEGEDGE,
    };
    gpio_config(&in);
    gpio_install_isr_service(0);
    gpio_isr_handler_add(CONFIG_GRIDNEST_GRID_SENSE_GPIO, on_edge, (void *)0);
    gpio_isr_handler_add(CONFIG_GRIDNEST_GEN_SENSE_GPIO, on_edge, (void *)1);
#endif
#endif
    ESP_LOGI(TAG, "%d relay channels", s_relay_count);
}

void hw_relay_apply(const bool *relay, int n)
{
    for (int i = 0; i < n && i < s_relay_count; i++) {
        int level = relay[i] ? 1 : 0;
        if (RELAY_ACTIVE_LOW) level = !level;
        gpio_set_level(s_relay_gpio[i], level);
    }
}

void hw_led(bool on)
{
    gpio_set_level(CONFIG_GRIDNEST_LED_GPIO, on);
}

#ifdef CONFIG_GRIDNEST_METER_SIM
static float jitter(float v, float pct)
{
    float r = (float)(esp_random() % 2001) / 1000.0f - 1.0f;
    return v * (1.0f + r * pct);
}
#endif

bool hw_meter_read(int ch, bool relay_on, proto_meter_t *out)
{
#ifdef CONFIG_GRIDNEST_METER_SIM
    static const float base[] = {140, 210, 1150, 60};
    static double wh[GUARD_MAX_CH];
    static int64_t last[GUARD_MAX_CH];
    int64_t now = (int64_t)app_now_ms();
    float w = relay_on ? jitter(base[ch % 4], 0.05f) : 0.0f;
    float v = jitter(229.0f, 0.01f);
    if (last[ch]) wh[ch] += w * (now - last[ch]) / 3600000.0;
    last[ch] = now;
    *out = (proto_meter_t){.v = v, .a = w / v, .w = w, .wh = (uint32_t)wh[ch], .hz = 50.0f, .pf = relay_on ? 0.93f : 0.0f};
    return true;
#else
    pzem_reading_t r;
    pzem_status_t st = pzem_port_read(CONFIG_GRIDNEST_PZEM_BASE_ADDR + ch, &r);
    if (st != PZEM_OK) {
        ESP_LOGW(TAG, "ch%d meter: %s", ch, pzem_status_str(st));
        return false;
    }
    *out = (proto_meter_t){.v = r.voltage, .a = r.current, .w = r.power, .wh = r.energy_wh, .hz = r.frequency, .pf = r.pf};
    return true;
#endif
}

uint32_t hw_sense_take(int which)
{
#ifdef CONFIG_GRIDNEST_METER_SIM
    return which == 0 ? 20 : 0;
#else
    uint32_t v = s_edges[which];
    s_edges[which] = 0;
    return v;
#endif
}
