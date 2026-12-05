#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define PROTO_MAX_CHANNELS 8
#define PROTO_URL_MAX 256

typedef struct {
    int channels;
    bool failsafe[PROTO_MAX_CHANNELS];
    float trip_w[PROTO_MAX_CHANNELS];
} proto_config_t;

typedef struct {
    char url[PROTO_URL_MAX];
    uint8_t sha256[32];
} proto_ota_t;

typedef struct {
    const char *fw;
    const char *ip;
    int rssi;
    uint32_t uptime_s;
    uint32_t heap;
    const char *reset;
    const char *ota;
} proto_status_t;

typedef struct {
    float v, a, w, hz, pf;
    uint32_t wh;
    bool trip;
} proto_meter_t;

int proto_meter_json(char *buf, size_t n, const proto_meter_t *m);
int proto_status_json(char *buf, size_t n, const proto_status_t *s);
int proto_source_json(char *buf, size_t n, bool grid, bool gen);

bool proto_parse_config(const char *json, size_t len, proto_config_t *out);
bool proto_parse_ota(const char *json, size_t len, proto_ota_t *out);
int proto_parse_switch(const char *payload, size_t len);

int proto_topic(char *buf, size_t n, const char *node, const char *suffix);
int proto_topic_ch(char *buf, size_t n, const char *node, int ch, const char *suffix);
int proto_match_ch(const char *topic, size_t len, const char *node, const char *suffix);
bool proto_match(const char *topic, size_t len, const char *node, const char *suffix);
