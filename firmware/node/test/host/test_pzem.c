#include <string.h>

#include "pzem.h"
#include "unity.h"

static void frame(uint8_t addr, const uint16_t regs[10], uint8_t out[25])
{
    out[0] = addr;
    out[1] = 0x04;
    out[2] = 20;
    for (int i = 0; i < 10; i++) {
        out[3 + i * 2] = regs[i] >> 8;
        out[4 + i * 2] = regs[i] & 0xFF;
    }
    uint16_t crc = pzem_crc16(out, 23);
    out[23] = crc & 0xFF;
    out[24] = crc >> 8;
}

void test_read_request_matches_datasheet(void)
{
    uint8_t req[8];
    pzem_build_read(0xF8, req);
    const uint8_t want[] = {0xF8, 0x04, 0x00, 0x00, 0x00, 0x0A, 0x64, 0x64};
    TEST_ASSERT_EQUAL_HEX8_ARRAY(want, req, 8);
}

void test_reset_request_matches_datasheet(void)
{
    uint8_t req[4];
    pzem_build_reset_energy(0xF8, req);
    const uint8_t want[] = {0xF8, 0x42, 0xC2, 0x41};
    TEST_ASSERT_EQUAL_HEX8_ARRAY(want, req, 4);
}

void test_set_address_frame(void)
{
    uint8_t req[8];
    pzem_build_set_addr(0xF8, 0x03, req);
    TEST_ASSERT_EQUAL_HEX8(0x06, req[1]);
    TEST_ASSERT_EQUAL_HEX8(0x02, req[3]);
    TEST_ASSERT_EQUAL_HEX8(0x03, req[5]);
    TEST_ASSERT_EQUAL_HEX16(pzem_crc16(req, 6), req[6] | req[7] << 8);
}

void test_parse_scales_and_word_order(void)
{
    const uint16_t regs[10] = {2301, 0x5A10, 0x0001, 0x86A0, 0x0001, 0x3039, 0x0000, 500, 87, 0};
    uint8_t buf[25];
    frame(0x02, regs, buf);
    pzem_reading_t r;
    TEST_ASSERT_EQUAL(PZEM_OK, pzem_parse_read(0x02, buf, sizeof(buf), &r));
    TEST_ASSERT_FLOAT_WITHIN(0.01, 230.1, r.voltage);
    TEST_ASSERT_FLOAT_WITHIN(0.001, 88.592, r.current);
    TEST_ASSERT_FLOAT_WITHIN(0.05, 10000.0, r.power);
    TEST_ASSERT_EQUAL_UINT32(12345, r.energy_wh);
    TEST_ASSERT_FLOAT_WITHIN(0.01, 50.0, r.frequency);
    TEST_ASSERT_FLOAT_WITHIN(0.001, 0.87, r.pf);
    TEST_ASSERT_FALSE(r.alarm);
}

void test_parse_rejects_corruption(void)
{
    const uint16_t regs[10] = {2301, 100, 0, 230, 0, 1, 0, 500, 100, 0xFFFF};
    uint8_t buf[25];
    frame(0x01, regs, buf);
    pzem_reading_t r;
    TEST_ASSERT_EQUAL(PZEM_OK, pzem_parse_read(0x01, buf, 25, &r));
    TEST_ASSERT_TRUE(r.alarm);
    TEST_ASSERT_EQUAL(PZEM_ERR_SHORT, pzem_parse_read(0x01, buf, 24, &r));
    TEST_ASSERT_EQUAL(PZEM_ERR_ADDR, pzem_parse_read(0x02, buf, 25, &r));
    buf[5] ^= 0x01;
    TEST_ASSERT_EQUAL(PZEM_ERR_CRC, pzem_parse_read(0x01, buf, 25, &r));
}

void test_parse_exception_and_range(void)
{
    uint8_t ex[5] = {0x01, 0x84, 0x02, 0, 0};
    uint16_t crc = pzem_crc16(ex, 3);
    ex[3] = crc & 0xFF;
    ex[4] = crc >> 8;
    pzem_reading_t r;
    TEST_ASSERT_EQUAL(PZEM_ERR_EXCEPTION, pzem_parse_read(0x01, ex, 5, &r));
    const uint16_t bad[10] = {4000, 0, 0, 0, 0, 0, 0, 500, 100, 0};
    uint8_t buf[25];
    frame(0x01, bad, buf);
    TEST_ASSERT_EQUAL(PZEM_ERR_RANGE, pzem_parse_read(0x01, buf, 25, &r));
}
