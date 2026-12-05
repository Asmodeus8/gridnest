#include "guard.h"

#include <string.h>

#define MAINS_MIN_EDGES 6
#define MAINS_ON_WINDOWS 3
#define MAINS_OFF_WINDOWS 5

static void apply_failsafe(guard_t *g)
{
    for (int i = 0; i < g->channels; i++) {
        g->relay[i] = g->failsafe[i] && !g->trip[i];
    }
}

void guard_init(guard_t *g, int channels, uint32_t failsafe_after_ms, uint32_t now_ms)
{
    memset(g, 0, sizeof(*g));
    g->channels = channels > GUARD_MAX_CH ? GUARD_MAX_CH : channels;
    g->failsafe_after_ms = failsafe_after_ms;
    g->link_down_since = now_ms;
    g->in_failsafe = true;
    apply_failsafe(g);
}

void guard_init_failsafe_from_config(guard_t *g)
{
    g->in_failsafe = true;
    apply_failsafe(g);
}

void guard_set_config(guard_t *g, int channels, const bool *failsafe, const float *trip_w)
{
    if (channels > GUARD_MAX_CH) channels = GUARD_MAX_CH;
    if (channels > g->channels) g->channels = channels;
    for (int i = 0; i < channels; i++) {
        g->failsafe[i] = failsafe[i];
        g->trip_w[i] = trip_w[i];
    }
}

bool guard_command(guard_t *g, int ch, bool on)
{
    if (ch < 0 || ch >= g->channels) return false;
    g->in_failsafe = false;
    if (on) {
        g->trip[ch] = false;
        g->over[ch] = 0;
    }
    bool changed = g->relay[ch] != on;
    g->relay[ch] = on;
    return changed;
}

bool guard_meter(guard_t *g, int ch, float watts)
{
    if (ch < 0 || ch >= g->channels || !g->relay[ch]) return false;
    float lim = g->trip_w[ch];
    if (lim <= 0 || watts <= lim) {
        g->over[ch] = 0;
        return false;
    }
    if (++g->over[ch] < GUARD_TRIP_SAMPLES) return false;
    g->trip[ch] = true;
    g->relay[ch] = false;
    g->over[ch] = 0;
    return true;
}

void guard_link(guard_t *g, bool up, uint32_t now_ms)
{
    if (up == g->link_up) return;
    g->link_up = up;
    if (!up) g->link_down_since = now_ms;
}

bool guard_tick(guard_t *g, uint32_t now_ms)
{
    if (g->link_up || g->in_failsafe) return false;
    if (now_ms - g->link_down_since < g->failsafe_after_ms) return false;
    bool before[GUARD_MAX_CH];
    memcpy(before, g->relay, sizeof(before));
    g->in_failsafe = true;
    apply_failsafe(g);
    return memcmp(before, g->relay, sizeof(before)) != 0;
}

bool mains_update(mains_t *m, uint32_t edges)
{
    bool live = edges >= MAINS_MIN_EDGES;
    if (live) {
        m->off_count = 0;
        if (m->on_count < MAINS_ON_WINDOWS) m->on_count++;
        if (!m->present && m->on_count >= MAINS_ON_WINDOWS) {
            m->present = true;
            return true;
        }
    } else {
        m->on_count = 0;
        if (m->off_count < MAINS_OFF_WINDOWS) m->off_count++;
        if (m->present && m->off_count >= MAINS_OFF_WINDOWS) {
            m->present = false;
            return true;
        }
    }
    return false;
}
