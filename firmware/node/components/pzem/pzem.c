#include "pzem.h"

uint16_t pzem_crc16(const uint8_t *buf, size_t len)
{
    uint16_t crc = 0xFFFF;
    for (size_t i = 0; i < len; i++) {
        crc ^= buf[i];
        for (int b = 0; b < 8; b++) {
            crc = (crc & 1) ? (crc >> 1) ^ 0xA001 : crc >> 1;
        }
    }
    return crc;
}

static void put_crc(uint8_t *buf, size_t len)
{
    uint16_t crc = pzem_crc16(buf, len);
    buf[len] = crc & 0xFF;
    buf[len + 1] = crc >> 8;
}

size_t pzem_build_read(uint8_t addr, uint8_t out[PZEM_READ_REQ_LEN])
{
    out[0] = addr;
    out[1] = 0x04;
    out[2] = 0x00;
    out[3] = 0x00;
    out[4] = 0x00;
    out[5] = 0x0A;
    put_crc(out, 6);
    return PZEM_READ_REQ_LEN;
}

size_t pzem_build_reset_energy(uint8_t addr, uint8_t out[PZEM_RESET_REQ_LEN])
{
    out[0] = addr;
    out[1] = 0x42;
    put_crc(out, 2);
    return PZEM_RESET_REQ_LEN;
}

size_t pzem_build_set_addr(uint8_t current, uint8_t next, uint8_t out[PZEM_SETADDR_REQ_LEN])
{
    out[0] = current;
    out[1] = 0x06;
    out[2] = 0x00;
    out[3] = 0x02;
    out[4] = 0x00;
    out[5] = next;
    put_crc(out, 6);
    return PZEM_SETADDR_REQ_LEN;
}

static uint16_t reg(const uint8_t *data, int i)
{
    return (uint16_t)(data[i * 2] << 8 | data[i * 2 + 1]);
}

static uint32_t reg32(const uint8_t *data, int lo)
{
    return (uint32_t)reg(data, lo) | (uint32_t)reg(data, lo + 1) << 16;
}

pzem_status_t pzem_parse_read(uint8_t addr, const uint8_t *buf, size_t len, pzem_reading_t *out)
{
    if (len >= 5 && buf[1] == 0x84) {
        if (pzem_crc16(buf, 3) != (uint16_t)(buf[3] | buf[4] << 8)) {
            return PZEM_ERR_CRC;
        }
        return PZEM_ERR_EXCEPTION;
    }
    if (len < PZEM_READ_RESP_LEN) {
        return PZEM_ERR_SHORT;
    }
    if (pzem_crc16(buf, 23) != (uint16_t)(buf[23] | buf[24] << 8)) {
        return PZEM_ERR_CRC;
    }
    if (addr != PZEM_DEFAULT_ADDR && buf[0] != addr) {
        return PZEM_ERR_ADDR;
    }
    if (buf[1] != 0x04 || buf[2] != 20) {
        return PZEM_ERR_FUNC;
    }
    const uint8_t *d = buf + 3;
    pzem_reading_t r = {
        .voltage = reg(d, 0) / 10.0f,
        .current = reg32(d, 1) / 1000.0f,
        .power = reg32(d, 3) / 10.0f,
        .energy_wh = reg32(d, 5),
        .frequency = reg(d, 7) / 10.0f,
        .pf = reg(d, 8) / 100.0f,
        .alarm = reg(d, 9) == 0xFFFF,
    };
    if (r.voltage > 300.0f || r.frequency > 70.0f || r.pf > 1.0f || r.current > 100.0f) {
        return PZEM_ERR_RANGE;
    }
    *out = r;
    return PZEM_OK;
}

const char *pzem_status_str(pzem_status_t s)
{
    switch (s) {
    case PZEM_OK: return "ok";
    case PZEM_ERR_SHORT: return "short frame";
    case PZEM_ERR_CRC: return "bad crc";
    case PZEM_ERR_ADDR: return "wrong address";
    case PZEM_ERR_FUNC: return "bad function";
    case PZEM_ERR_EXCEPTION: return "device exception";
    case PZEM_ERR_RANGE: return "out of range";
    }
    return "unknown";
}
