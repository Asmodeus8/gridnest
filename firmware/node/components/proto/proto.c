#include "proto.h"

#include <ctype.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>

static float finite_or_zero(float v)
{
    return isfinite(v) ? v : 0.0f;
}

int proto_meter_json(char *buf, size_t n, const proto_meter_t *m)
{
    return snprintf(buf, n, "{\"v\":%.1f,\"a\":%.3f,\"w\":%.1f,\"wh\":%lu,\"hz\":%.1f,\"pf\":%.2f,\"trip\":%s}",
                    finite_or_zero(m->v), finite_or_zero(m->a), finite_or_zero(m->w), (unsigned long)m->wh,
                    finite_or_zero(m->hz), finite_or_zero(m->pf), m->trip ? "true" : "false");
}

static int put_escaped(char *buf, size_t n, const char *s)
{
    size_t o = 0;
    for (; s && *s; s++) {
        unsigned char c = (unsigned char)*s;
        if (c == '"' || c == '\\') {
            if (o + 2 >= n) break;
            buf[o++] = '\\';
            buf[o++] = (char)c;
        } else if (c >= 0x20) {
            if (o + 1 >= n) break;
            buf[o++] = (char)c;
        }
    }
    if (n) buf[o < n ? o : n - 1] = 0;
    return (int)o;
}

int proto_status_json(char *buf, size_t n, const proto_status_t *s)
{
    char fw[48], ip[24], reset[24], ota[48];
    put_escaped(fw, sizeof(fw), s->fw);
    put_escaped(ip, sizeof(ip), s->ip);
    put_escaped(reset, sizeof(reset), s->reset);
    put_escaped(ota, sizeof(ota), s->ota);
    return snprintf(buf, n,
                    "{\"online\":true,\"fw\":\"%s\",\"ip\":\"%s\",\"rssi\":%d,\"uptime\":%lu,\"heap\":%lu,\"reset\":\"%s\",\"ota\":\"%s\"}",
                    fw, ip, s->rssi, (unsigned long)s->uptime_s, (unsigned long)s->heap, reset, ota);
}

int proto_source_json(char *buf, size_t n, bool grid, bool gen)
{
    return snprintf(buf, n, "{\"grid\":%s,\"gen\":%s}", grid ? "true" : "false", gen ? "true" : "false");
}

static const char *skip_ws(const char *p, const char *end)
{
    while (p < end && isspace((unsigned char)*p)) p++;
    return p;
}

static const char *skip_string(const char *p, const char *end)
{
    p++;
    while (p < end) {
        if (*p == '\\') {
            p += 2;
            continue;
        }
        if (*p == '"') return p + 1;
        p++;
    }
    return NULL;
}

static const char *find_key(const char *json, size_t len, const char *key)
{
    const char *p = json, *end = json + len;
    size_t klen = strlen(key);
    int depth = 0;
    bool expect_key = false;
    while (p && p < end) {
        char c = *p;
        if (c == '"') {
            const char *s = p + 1;
            const char *after = skip_string(p, end);
            if (!after) return NULL;
            if (depth == 1 && expect_key) {
                const char *q = skip_ws(after, end);
                if (q < end && *q == ':' && (size_t)(after - 1 - s) == klen && memcmp(s, key, klen) == 0) {
                    return skip_ws(q + 1, end);
                }
            }
            expect_key = false;
            p = after;
            continue;
        }
        if (c == '{' || c == '[') {
            depth++;
            expect_key = c == '{' && depth == 1;
        } else if (c == '}' || c == ']') {
            depth--;
        } else if (c == ',' && depth == 1) {
            expect_key = true;
        }
        p++;
    }
    return NULL;
}

static bool read_number(const char **pp, const char *end, double *out)
{
    const char *p = skip_ws(*pp, end);
    char tmp[32];
    size_t i = 0;
    while (p < end && i < sizeof(tmp) - 1 && (isdigit((unsigned char)*p) || *p == '-' || *p == '+' || *p == '.' || *p == 'e' || *p == 'E')) {
        tmp[i++] = *p++;
    }
    tmp[i] = 0;
    if (!i) return false;
    char *e;
    double v = strtod(tmp, &e);
    if (*e) return false;
    *out = v;
    *pp = p;
    return true;
}

static int read_array(const char *v, const char *end, double *out, int max)
{
    if (!v || v >= end || *v != '[') return -1;
    const char *p = v + 1;
    int n = 0;
    p = skip_ws(p, end);
    if (p < end && *p == ']') return 0;
    while (p < end) {
        double x;
        if (!read_number(&p, end, &x)) {
            p = skip_ws(p, end);
            if (p + 4 <= end && !memcmp(p, "true", 4)) {
                x = 1;
                p += 4;
            } else if (p + 5 <= end && !memcmp(p, "false", 5)) {
                x = 0;
                p += 5;
            } else {
                return -1;
            }
        }
        if (n < max) out[n] = x;
        n++;
        p = skip_ws(p, end);
        if (p < end && *p == ',') {
            p++;
            continue;
        }
        if (p < end && *p == ']') return n > max ? max : n;
        return -1;
    }
    return -1;
}

static bool read_string(const char *v, const char *end, char *out, size_t n)
{
    if (!v || v >= end || *v != '"' || n == 0) return false;
    const char *p = v + 1;
    size_t o = 0;
    while (p < end && *p != '"') {
        char c = *p++;
        if (c == '\\') {
            if (p >= end) return false;
            c = *p++;
            if (c != '"' && c != '\\' && c != '/') return false;
        }
        if (o + 1 >= n) return false;
        out[o++] = c;
    }
    if (p >= end) return false;
    out[o] = 0;
    return true;
}

bool proto_parse_config(const char *json, size_t len, proto_config_t *out)
{
    const char *end = json + len;
    proto_config_t c = {0};
    const char *v = find_key(json, len, "channels");
    double d;
    if (!v || !read_number(&v, end, &d) || d < 1 || d > PROTO_MAX_CHANNELS) return false;
    c.channels = (int)d;
    double arr[PROTO_MAX_CHANNELS];
    int n = read_array(find_key(json, len, "failsafe"), end, arr, PROTO_MAX_CHANNELS);
    for (int i = 0; i < n; i++) c.failsafe[i] = arr[i] != 0;
    n = read_array(find_key(json, len, "trip_w"), end, arr, PROTO_MAX_CHANNELS);
    for (int i = 0; i < n; i++) c.trip_w[i] = arr[i] > 0 ? (float)arr[i] : 0;
    *out = c;
    return true;
}

static int hexval(char c)
{
    if (c >= '0' && c <= '9') return c - '0';
    c = (char)tolower((unsigned char)c);
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    return -1;
}

bool proto_parse_ota(const char *json, size_t len, proto_ota_t *out)
{
    const char *end = json + len;
    proto_ota_t o = {0};
    char hex[80];
    if (!read_string(find_key(json, len, "url"), end, o.url, sizeof(o.url))) return false;
    if (strncmp(o.url, "http://", 7) && strncmp(o.url, "https://", 8)) return false;
    if (!read_string(find_key(json, len, "sha256"), end, hex, sizeof(hex)) || strlen(hex) != 64) return false;
    for (int i = 0; i < 32; i++) {
        int hi = hexval(hex[i * 2]), lo = hexval(hex[i * 2 + 1]);
        if (hi < 0 || lo < 0) return false;
        o.sha256[i] = (uint8_t)(hi << 4 | lo);
    }
    *out = o;
    return true;
}

int proto_parse_switch(const char *payload, size_t len)
{
    while (len && isspace((unsigned char)payload[len - 1])) len--;
    while (len && isspace((unsigned char)*payload)) {
        payload++;
        len--;
    }
    if ((len == 1 && *payload == '1') || (len == 2 && !strncasecmp(payload, "on", 2))) return 1;
    if ((len == 1 && *payload == '0') || (len == 3 && !strncasecmp(payload, "off", 3))) return 0;
    return -1;
}

int proto_topic(char *buf, size_t n, const char *node, const char *suffix)
{
    return snprintf(buf, n, "gridnest/%s/%s", node, suffix);
}

int proto_topic_ch(char *buf, size_t n, const char *node, int ch, const char *suffix)
{
    return snprintf(buf, n, "gridnest/%s/ch/%d/%s", node, ch, suffix);
}

static const char *match_prefix(const char *topic, const char *end, const char *node)
{
    static const char root[] = "gridnest/";
    size_t rl = sizeof(root) - 1, nl = strlen(node);
    if ((size_t)(end - topic) < rl + nl + 1) return NULL;
    if (memcmp(topic, root, rl) || memcmp(topic + rl, node, nl) || topic[rl + nl] != '/') return NULL;
    return topic + rl + nl + 1;
}

bool proto_match(const char *topic, size_t len, const char *node, const char *suffix)
{
    const char *end = topic + len;
    const char *p = match_prefix(topic, end, node);
    size_t sl = strlen(suffix);
    return p && (size_t)(end - p) == sl && !memcmp(p, suffix, sl);
}

int proto_match_ch(const char *topic, size_t len, const char *node, const char *suffix)
{
    const char *end = topic + len;
    const char *p = match_prefix(topic, end, node);
    if (!p || end - p < 5 || memcmp(p, "ch/", 3)) return -1;
    p += 3;
    int ch = 0, digits = 0;
    while (p < end && isdigit((unsigned char)*p) && digits < 2) {
        ch = ch * 10 + (*p++ - '0');
        digits++;
    }
    if (!digits || p >= end || *p != '/') return -1;
    p++;
    size_t sl = strlen(suffix);
    if ((size_t)(end - p) != sl || memcmp(p, suffix, sl)) return -1;
    return ch < PROTO_MAX_CHANNELS ? ch : -1;
}
