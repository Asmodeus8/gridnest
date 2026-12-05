#pragma once

#include <stdbool.h>
#include <stdint.h>

#define GUARD_MAX_CH 8
#define GUARD_TRIP_SAMPLES 2

typedef struct {
    int channels;
    bool failsafe[GUARD_MAX_CH];
    float trip_w[GUARD_MAX_CH];
    bool relay[GUARD_MAX_CH];
    bool trip[GUARD_MAX_CH];
    uint8_t over[GUARD_MAX_CH];
    bool link_up;
    bool in_failsafe;
    uint32_t link_down_since;
    uint32_t failsafe_after_ms;
} guard_t;

typedef struct {
    uint8_t on_count;
    uint8_t off_count;
    bool present;
} mains_t;

void guard_init(guard_t *g, int channels, uint32_t failsafe_after_ms, uint32_t now_ms);
void guard_init_failsafe_from_config(guard_t *g);
void guard_set_config(guard_t *g, int channels, const bool *failsafe, const float *trip_w);
bool guard_command(guard_t *g, int ch, bool on);
bool guard_meter(guard_t *g, int ch, float watts);
void guard_link(guard_t *g, bool up, uint32_t now_ms);
bool guard_tick(guard_t *g, uint32_t now_ms);

bool mains_update(mains_t *m, uint32_t edges);
