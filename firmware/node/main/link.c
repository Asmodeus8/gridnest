#include <stdio.h>
#include <string.h>

#include "app.h"
#include "esp_app_desc.h"
#include "esp_log.h"
#include "esp_system.h"
#include "mqtt_client.h"

static const char *TAG = "link";
static esp_mqtt_client_handle_t s_client;
static volatile bool s_up;
static char s_will_topic[64];

static const char *reset_reason(void)
{
    switch (esp_reset_reason()) {
    case ESP_RST_POWERON: return "poweron";
    case ESP_RST_SW: return "software";
    case ESP_RST_PANIC: return "panic";
    case ESP_RST_INT_WDT:
    case ESP_RST_TASK_WDT:
    case ESP_RST_WDT: return "watchdog";
    case ESP_RST_BROWNOUT: return "brownout";
    case ESP_RST_DEEPSLEEP: return "deepsleep";
    default: return "other";
    }
}

bool link_up(void)
{
    return s_up;
}

static void publish(const char *topic, const char *data, int qos, bool retain)
{
    if (s_client && s_up) {
        esp_mqtt_client_enqueue(s_client, topic, data, 0, qos, retain, true);
    }
}

void link_publish_status(void)
{
    char ip[20], body[256];
    net_ip(ip, sizeof(ip));
    proto_status_t st = {
        .fw = esp_app_get_description()->version,
        .ip = ip,
        .rssi = net_rssi(),
        .uptime_s = app_now_ms() / 1000,
        .heap = esp_get_free_heap_size(),
        .reset = reset_reason(),
        .ota = ota_state(),
    };
    proto_status_json(body, sizeof(body), &st);
    publish(s_will_topic, body, 1, true);
}

void link_publish_channel_state(int ch, bool on)
{
    char t[80];
    proto_topic_ch(t, sizeof(t), g_settings.node, ch, "state");
    publish(t, on ? "1" : "0", 1, true);
}

void link_publish_meter(int ch, const proto_meter_t *m)
{
    char t[80], body[160];
    proto_topic_ch(t, sizeof(t), g_settings.node, ch, "meter");
    proto_meter_json(body, sizeof(body), m);
    publish(t, body, 0, false);
}

void link_publish_source(bool grid, bool gen)
{
    char t[80], body[48];
    proto_topic(t, sizeof(t), g_settings.node, "source");
    proto_source_json(body, sizeof(body), grid, gen);
    publish(t, body, 1, true);
}

void link_publish_ota(const char *msg)
{
    char t[80];
    proto_topic(t, sizeof(t), g_settings.node, "ota/status");
    publish(t, msg, 1, false);
}

static void on_connected(void)
{
    char t[80];
    s_up = true;
    app_lock();
    guard_link(app_guard(), true, app_now_ms());
    app_unlock();
    proto_topic(t, sizeof(t), g_settings.node, "ch/+/set");
    esp_mqtt_client_subscribe(s_client, t, 1);
    proto_topic(t, sizeof(t), g_settings.node, "config");
    esp_mqtt_client_subscribe(s_client, t, 1);
    proto_topic(t, sizeof(t), g_settings.node, "ota");
    esp_mqtt_client_subscribe(s_client, t, 1);
    link_publish_status();
    app_lock();
    guard_t *g = app_guard();
    for (int i = 0; i < g->channels; i++) link_publish_channel_state(i, g->relay[i]);
    app_unlock();
    ota_mark_valid_if_pending();
    hw_led(true);
    ESP_LOGI(TAG, "connected to hub");
}

static void on_data(esp_mqtt_event_handle_t e)
{
    if (e->current_data_offset != 0 || e->data_len != e->total_data_len) return;
    int ch = proto_match_ch(e->topic, e->topic_len, g_settings.node, "set");
    if (ch >= 0) {
        int v = proto_parse_switch(e->data, e->data_len);
        if (v < 0) return;
        app_lock();
        guard_command(app_guard(), ch, v == 1);
        app_unlock();
        app_sync_relays();
        link_publish_channel_state(ch, v == 1);
        return;
    }
    if (proto_match(e->topic, e->topic_len, g_settings.node, "config")) {
        proto_config_t c;
        if (!proto_parse_config(e->data, e->data_len, &c)) {
            ESP_LOGW(TAG, "bad config");
            return;
        }
        app_lock();
        guard_set_config(app_guard(), c.channels, c.failsafe, c.trip_w);
        app_unlock();
        app_save_config(&c);
        ESP_LOGI(TAG, "config: %d channels", c.channels);
        return;
    }
    if (proto_match(e->topic, e->topic_len, g_settings.node, "ota")) {
        proto_ota_t req;
        if (proto_parse_ota(e->data, e->data_len, &req)) {
            ota_request(&req);
        } else {
            link_publish_ota("rejected: bad request");
        }
    }
}

static void on_event(void *arg, esp_event_base_t base, int32_t id, void *data)
{
    esp_mqtt_event_handle_t e = data;
    switch ((esp_mqtt_event_id_t)id) {
    case MQTT_EVENT_CONNECTED:
        on_connected();
        break;
    case MQTT_EVENT_DISCONNECTED:
        if (s_up) ESP_LOGW(TAG, "hub lost");
        s_up = false;
        app_lock();
        guard_link(app_guard(), false, app_now_ms());
        app_unlock();
        hw_led(false);
        break;
    case MQTT_EVENT_DATA:
        on_data(e);
        break;
    default:
        break;
    }
}

void link_start(void)
{
    static char client_id[40];
    snprintf(client_id, sizeof(client_id), "%s", g_settings.node);
    proto_topic(s_will_topic, sizeof(s_will_topic), g_settings.node, "status");
    const esp_mqtt_client_config_t cfg = {
        .broker.address.uri = g_settings.mqtt_uri,
        .credentials.username = g_settings.node,
        .credentials.client_id = client_id,
        .credentials.authentication.password = g_settings.mqtt_pass,
        .session.keepalive = 15,
        .session.last_will = {.topic = s_will_topic, .msg = "{\"online\":false}", .qos = 1, .retain = 1},
        .network.reconnect_timeout_ms = 3000,
        .buffer.size = 1024,
    };
    s_client = esp_mqtt_client_init(&cfg);
    esp_mqtt_client_register_event(s_client, ESP_EVENT_ANY_ID, on_event, NULL);
    esp_mqtt_client_start(s_client);
}
