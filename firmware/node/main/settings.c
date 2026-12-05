#include <stdio.h>
#include <string.h>

#include "app.h"
#include "argtable3/argtable3.h"
#include "esp_console.h"
#include "esp_log.h"
#include "esp_system.h"
#include "nvs.h"

static const char *TAG = "settings";

settings_t g_settings;

static void load_str(nvs_handle_t h, const char *key, char *dst, size_t n, const char *def)
{
    size_t len = n;
    if (nvs_get_str(h, key, dst, &len) != ESP_OK) {
        strlcpy(dst, def, n);
    }
}

void settings_load(void)
{
    nvs_handle_t h = 0;
    bool open = nvs_open("gridnest", NVS_READONLY, &h) == ESP_OK;
    const char *wifi_ssid = "", *wifi_pass = "";
#ifdef CONFIG_GRIDNEST_NET_WIFI
    wifi_ssid = CONFIG_GRIDNEST_WIFI_SSID;
    wifi_pass = CONFIG_GRIDNEST_WIFI_PASSWORD;
#endif
    if (open) {
        load_str(h, "node", g_settings.node, sizeof(g_settings.node), CONFIG_GRIDNEST_NODE_ID);
        load_str(h, "mqtt_uri", g_settings.mqtt_uri, sizeof(g_settings.mqtt_uri), CONFIG_GRIDNEST_MQTT_URI);
        load_str(h, "mqtt_pass", g_settings.mqtt_pass, sizeof(g_settings.mqtt_pass), CONFIG_GRIDNEST_MQTT_PASSWORD);
        load_str(h, "wifi_ssid", g_settings.wifi_ssid, sizeof(g_settings.wifi_ssid), wifi_ssid);
        load_str(h, "wifi_pass", g_settings.wifi_pass, sizeof(g_settings.wifi_pass), wifi_pass);
        nvs_close(h);
    } else {
        strlcpy(g_settings.node, CONFIG_GRIDNEST_NODE_ID, sizeof(g_settings.node));
        strlcpy(g_settings.mqtt_uri, CONFIG_GRIDNEST_MQTT_URI, sizeof(g_settings.mqtt_uri));
        strlcpy(g_settings.mqtt_pass, CONFIG_GRIDNEST_MQTT_PASSWORD, sizeof(g_settings.mqtt_pass));
        strlcpy(g_settings.wifi_ssid, wifi_ssid, sizeof(g_settings.wifi_ssid));
        strlcpy(g_settings.wifi_pass, wifi_pass, sizeof(g_settings.wifi_pass));
    }
    ESP_LOGI(TAG, "node %s, hub %s", g_settings.node, g_settings.mqtt_uri);
}

esp_err_t settings_set(const char *key, const char *value)
{
    nvs_handle_t h;
    esp_err_t err = nvs_open("gridnest", NVS_READWRITE, &h);
    if (err != ESP_OK) return err;
    err = value ? nvs_set_str(h, key, value) : nvs_erase_key(h, key);
    if (err == ESP_OK || err == ESP_ERR_NVS_NOT_FOUND) err = nvs_commit(h);
    nvs_close(h);
    return err;
}

static struct {
    struct arg_str *key;
    struct arg_str *value;
    struct arg_end *end;
} set_args;

static const char *const keys[] = {"node", "mqtt_uri", "mqtt_pass", "wifi_ssid", "wifi_pass"};

static int cmd_set(int argc, char **argv)
{
    if (arg_parse(argc, argv, (void **)&set_args)) {
        arg_print_errors(stderr, set_args.end, argv[0]);
        return 1;
    }
    const char *key = set_args.key->sval[0];
    bool known = false;
    for (size_t i = 0; i < sizeof(keys) / sizeof(keys[0]); i++) known |= !strcmp(key, keys[i]);
    if (!known) {
        printf("unknown key, use one of: node mqtt_uri mqtt_pass wifi_ssid wifi_pass\n");
        return 1;
    }
    const char *value = set_args.value->count ? set_args.value->sval[0] : NULL;
    esp_err_t err = settings_set(key, value);
    printf("%s %s: %s\n", value ? "set" : "cleared", key, esp_err_to_name(err));
    return err == ESP_OK ? 0 : 1;
}

static int cmd_show(int argc, char **argv)
{
    char ip[20];
    net_ip(ip, sizeof(ip));
    printf("node      %s\nhub       %s\nwifi      %s\nip        %s\nlink      %s\nota       %s\n",
           g_settings.node, g_settings.mqtt_uri, g_settings.wifi_ssid[0] ? g_settings.wifi_ssid : "-", ip,
           link_up() ? "up" : "down", ota_state());
    app_lock();
    guard_t *g = app_guard();
    for (int i = 0; i < g->channels; i++) {
        printf("ch%d       %s%s failsafe=%d trip=%.0fW\n", i, g->relay[i] ? "on" : "off", g->trip[i] ? " TRIPPED" : "",
               g->failsafe[i], g->trip_w[i]);
    }
    app_unlock();
    return 0;
}

static int cmd_restart(int argc, char **argv)
{
    esp_restart();
    return 0;
}

void settings_console_start(void)
{
    esp_console_repl_t *repl = NULL;
    esp_console_repl_config_t cfg = ESP_CONSOLE_REPL_CONFIG_DEFAULT();
    cfg.prompt = "gridnest>";
    cfg.max_cmdline_length = 160;
    esp_console_dev_uart_config_t uart = ESP_CONSOLE_DEV_UART_CONFIG_DEFAULT();
    if (esp_console_new_repl_uart(&uart, &cfg, &repl) != ESP_OK) {
        ESP_LOGW(TAG, "console unavailable");
        return;
    }
    set_args.key = arg_str1(NULL, NULL, "<key>", "node | mqtt_uri | mqtt_pass | wifi_ssid | wifi_pass");
    set_args.value = arg_str0(NULL, NULL, "<value>", "omit to clear");
    set_args.end = arg_end(2);
    const esp_console_cmd_t cmds[] = {
        {.command = "set", .help = "Store a setting in NVS (applies after restart)", .func = cmd_set, .argtable = &set_args},
        {.command = "show", .help = "Print settings, link and relay state", .func = cmd_show},
        {.command = "restart", .help = "Reboot", .func = cmd_restart},
    };
    for (size_t i = 0; i < sizeof(cmds) / sizeof(cmds[0]); i++) esp_console_cmd_register(&cmds[i]);
    esp_console_register_help_command();
    esp_console_start_repl(repl);
}
