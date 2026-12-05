#pragma once

#include <stdbool.h>
#include <stdint.h>

#include "esp_err.h"
#include "guard.h"
#include "proto.h"

typedef struct {
    char node[32];
    char mqtt_uri[128];
    char mqtt_pass[64];
    char wifi_ssid[33];
    char wifi_pass[65];
} settings_t;

extern settings_t g_settings;

void settings_load(void);
esp_err_t settings_set(const char *key, const char *value);
void settings_console_start(void);

esp_err_t net_start(void);
bool net_up(void);
void net_ip(char *buf, int n);
int net_rssi(void);

void hw_init(void);
void hw_relay_apply(const bool *relay, int n);
bool hw_meter_read(int ch, bool relay_on, proto_meter_t *out);
uint32_t hw_sense_take(int which);
void hw_led(bool on);

void link_start(void);
bool link_up(void);
void link_publish_channel_state(int ch, bool on);
void link_publish_meter(int ch, const proto_meter_t *m);
void link_publish_source(bool grid, bool gen);
void link_publish_status(void);
void link_publish_ota(const char *msg);

void ota_request(const proto_ota_t *req);
const char *ota_state(void);
void ota_mark_valid_if_pending(void);

void app_lock(void);
void app_unlock(void);
guard_t *app_guard(void);
void app_sync_relays(void);
uint32_t app_now_ms(void);
void app_save_config(const proto_config_t *c);
