#include <stdio.h>
#include <string.h>

#include "app.h"
#include "esp_http_client.h"
#include "esp_log.h"
#include "esp_ota_ops.h"
#include "esp_system.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "psa/crypto.h"

static const char *TAG = "ota";
static char s_state[48] = "";
static volatile bool s_busy;
static proto_ota_t s_req;

const char *ota_state(void)
{
    return s_state;
}

static void set_state(const char *fmt, int v)
{
    snprintf(s_state, sizeof(s_state), fmt, v);
    link_publish_ota(s_state);
    ESP_LOGI(TAG, "%s", s_state);
}

void ota_mark_valid_if_pending(void)
{
    esp_ota_img_states_t st;
    const esp_partition_t *running = esp_ota_get_running_partition();
    if (esp_ota_get_state_partition(running, &st) == ESP_OK && st == ESP_OTA_IMG_PENDING_VERIFY) {
        esp_ota_mark_app_valid_cancel_rollback();
        strlcpy(s_state, "confirmed", sizeof(s_state));
        link_publish_ota(s_state);
    }
}

static esp_err_t run(void)
{
    const esp_partition_t *target = esp_ota_get_next_update_partition(NULL);
    if (!target) return ESP_ERR_NOT_FOUND;
    esp_http_client_config_t hc = {.url = s_req.url, .timeout_ms = 10000, .buffer_size = 2048};
    esp_http_client_handle_t http = esp_http_client_init(&hc);
    esp_err_t err = esp_http_client_open(http, 0);
    if (err != ESP_OK) {
        esp_http_client_cleanup(http);
        return err;
    }
    int64_t total = esp_http_client_fetch_headers(http);
    if (esp_http_client_get_status_code(http) != 200 || total <= 0 || total > (int64_t)target->size) {
        esp_http_client_cleanup(http);
        return ESP_ERR_INVALID_RESPONSE;
    }
    esp_ota_handle_t ota;
    err = esp_ota_begin(target, (size_t)total, &ota);
    if (err != ESP_OK) {
        esp_http_client_cleanup(http);
        return err;
    }
    psa_crypto_init();
    psa_hash_operation_t hash = PSA_HASH_OPERATION_INIT;
    psa_hash_setup(&hash, PSA_ALG_SHA_256);
    static char buf[2048];
    int64_t got = 0;
    int last_pct = -1;
    while (got < total) {
        int n = esp_http_client_read(http, buf, sizeof(buf));
        if (n <= 0) {
            err = ESP_ERR_INVALID_SIZE;
            break;
        }
        psa_hash_update(&hash, (const uint8_t *)buf, n);
        if ((err = esp_ota_write(ota, buf, n)) != ESP_OK) break;
        got += n;
        int pct = (int)(got * 100 / total);
        if (pct / 20 != last_pct / 20) {
            last_pct = pct;
            set_state("downloading %d%%", pct);
        }
    }
    esp_http_client_cleanup(http);
    uint8_t digest[32];
    size_t dlen = 0;
    psa_hash_finish(&hash, digest, sizeof(digest), &dlen);
    if (err == ESP_OK && (dlen != 32 || memcmp(digest, s_req.sha256, 32) != 0)) {
        err = ESP_ERR_INVALID_CRC;
    }
    if (err != ESP_OK) {
        esp_ota_abort(ota);
        return err;
    }
    if ((err = esp_ota_end(ota)) != ESP_OK) return err;
    return esp_ota_set_boot_partition(target);
}

static void task(void *arg)
{
    esp_err_t err = run();
    if (err == ESP_OK) {
        strlcpy(s_state, "verified, rebooting", sizeof(s_state));
        link_publish_ota(s_state);
        vTaskDelay(pdMS_TO_TICKS(1500));
        esp_restart();
    }
    snprintf(s_state, sizeof(s_state), "failed: %s", err == ESP_ERR_INVALID_CRC ? "sha256 mismatch" : esp_err_to_name(err));
    link_publish_ota(s_state);
    ESP_LOGE(TAG, "%s", s_state);
    s_busy = false;
    vTaskDelete(NULL);
}

void ota_request(const proto_ota_t *req)
{
    if (s_busy) {
        link_publish_ota("rejected: update already running");
        return;
    }
    s_busy = true;
    s_req = *req;
    strlcpy(s_state, "starting", sizeof(s_state));
    link_publish_ota(s_state);
    if (xTaskCreate(task, "ota", 6144, NULL, 4, NULL) != pdPASS) {
        s_busy = false;
        link_publish_ota("failed: no memory");
    }
}
