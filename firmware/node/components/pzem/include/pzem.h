#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define PZEM_DEFAULT_ADDR 0xF8
#define PZEM_READ_REQ_LEN 8
#define PZEM_READ_RESP_LEN 25
#define PZEM_RESET_REQ_LEN 4
#define PZEM_SETADDR_REQ_LEN 8

typedef struct {
    float voltage;
    float current;
    float power;
    uint32_t energy_wh;
    float frequency;
    float pf;
    bool alarm;
} pzem_reading_t;

typedef enum {
    PZEM_OK = 0,
    PZEM_ERR_SHORT,
    PZEM_ERR_CRC,
    PZEM_ERR_ADDR,
    PZEM_ERR_FUNC,
    PZEM_ERR_EXCEPTION,
    PZEM_ERR_RANGE,
} pzem_status_t;

uint16_t pzem_crc16(const uint8_t *buf, size_t len);
size_t pzem_build_read(uint8_t addr, uint8_t out[PZEM_READ_REQ_LEN]);
size_t pzem_build_reset_energy(uint8_t addr, uint8_t out[PZEM_RESET_REQ_LEN]);
size_t pzem_build_set_addr(uint8_t current, uint8_t next, uint8_t out[PZEM_SETADDR_REQ_LEN]);
pzem_status_t pzem_parse_read(uint8_t addr, const uint8_t *buf, size_t len, pzem_reading_t *out);
const char *pzem_status_str(pzem_status_t s);
