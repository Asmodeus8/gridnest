#include <string.h>

#include "proto.h"
#include "unity.h"

#define S(x) x, strlen(x)

void test_meter_json(void)
{
    char buf[160];
    proto_meter_t m = {.v = 229.94f, .a = 0.6551f, .w = 145.62f, .wh = 98765, .hz = 50.0f, .pf = 0.917f, .trip = false};
    proto_meter_json(buf, sizeof(buf), &m);
    TEST_ASSERT_EQUAL_STRING("{\"v\":229.9,\"a\":0.655,\"w\":145.6,\"wh\":98765,\"hz\":50.0,\"pf\":0.92,\"trip\":false}", buf);
}

void test_status_json_escapes(void)
{
    char buf[256];
    proto_status_t s = {.fw = "1.0\"x", .ip = "10.0.2.15", .rssi = -61, .uptime_s = 42, .heap = 1000, .reset = "poweron", .ota = ""};
    proto_status_json(buf, sizeof(buf), &s);
    TEST_ASSERT_NOT_NULL(strstr(buf, "\"fw\":\"1.0\\\"x\""));
    TEST_ASSERT_NOT_NULL(strstr(buf, "\"rssi\":-61"));
}

void test_parse_config_from_hub(void)
{
    proto_config_t c;
    const char *j = "{\"channels\":3,\"failsafe\":[1,0,1],\"trip_w\":[0,1600.5,0]}";
    TEST_ASSERT_TRUE(proto_parse_config(S(j), &c));
    TEST_ASSERT_EQUAL(3, c.channels);
    TEST_ASSERT_TRUE(c.failsafe[0]);
    TEST_ASSERT_FALSE(c.failsafe[1]);
    TEST_ASSERT_TRUE(c.failsafe[2]);
    TEST_ASSERT_FLOAT_WITHIN(0.01, 1600.5, c.trip_w[1]);
}

void test_parse_config_ignores_nested_keys_and_order(void)
{
    proto_config_t c;
    const char *j = " { \"meta\" : {\"channels\": 7, \"x\":\"channels\"}, \"trip_w\" : [ ], \"failsafe\":[true,false], \"channels\" : 2 } ";
    TEST_ASSERT_TRUE(proto_parse_config(S(j), &c));
    TEST_ASSERT_EQUAL(2, c.channels);
    TEST_ASSERT_TRUE(c.failsafe[0]);
}

void test_parse_config_rejects_bad_input(void)
{
    proto_config_t c;
    TEST_ASSERT_FALSE(proto_parse_config(S("{}"), &c));
    TEST_ASSERT_FALSE(proto_parse_config(S("{\"channels\":9}"), &c));
    TEST_ASSERT_FALSE(proto_parse_config(S("{\"channels\":\"2\"}"), &c));
    TEST_ASSERT_FALSE(proto_parse_config(S("{\"channels\":"), &c));
}

void test_parse_ota(void)
{
    proto_ota_t o;
    const char *j = "{\"url\":\"http:\\/\\/192.168.1.10:8080\\/fw\\/node-1.1.0.bin\",\"sha256\":\"00112233445566778899aabbccddeeff00112233445566778899AABBCCDDEEFF\"}";
    TEST_ASSERT_TRUE(proto_parse_ota(S(j), &o));
    TEST_ASSERT_EQUAL_STRING("http://192.168.1.10:8080/fw/node-1.1.0.bin", o.url);
    TEST_ASSERT_EQUAL_HEX8(0x00, o.sha256[0]);
    TEST_ASSERT_EQUAL_HEX8(0xFF, o.sha256[31]);
    TEST_ASSERT_FALSE(proto_parse_ota(S("{\"url\":\"ftp://x\",\"sha256\":\"00\"}"), &o));
    TEST_ASSERT_FALSE(proto_parse_ota(S("{\"url\":\"http://x/a.bin\",\"sha256\":\"zz112233445566778899aabbccddeeff00112233445566778899aabbccddeeff\"}"), &o));
}

void test_parse_switch(void)
{
    TEST_ASSERT_EQUAL(1, proto_parse_switch(S("1")));
    TEST_ASSERT_EQUAL(0, proto_parse_switch(S(" 0\n")));
    TEST_ASSERT_EQUAL(1, proto_parse_switch(S("ON")));
    TEST_ASSERT_EQUAL(0, proto_parse_switch(S("off")));
    TEST_ASSERT_EQUAL(-1, proto_parse_switch(S("2")));
    TEST_ASSERT_EQUAL(-1, proto_parse_switch(S("")));
}

void test_topics(void)
{
    char t[64];
    proto_topic_ch(t, sizeof(t), "node-living", 2, "set");
    TEST_ASSERT_EQUAL_STRING("gridnest/node-living/ch/2/set", t);
    TEST_ASSERT_EQUAL(2, proto_match_ch(S("gridnest/node-living/ch/2/set"), "node-living", "set"));
    TEST_ASSERT_EQUAL(-1, proto_match_ch(S("gridnest/node-living/ch/2/state"), "node-living", "set"));
    TEST_ASSERT_EQUAL(-1, proto_match_ch(S("gridnest/node-livingroom/ch/2/set"), "node-living", "set"));
    TEST_ASSERT_EQUAL(-1, proto_match_ch(S("gridnest/node-living/ch/9/set"), "node-living", "set"));
    TEST_ASSERT_EQUAL(-1, proto_match_ch(S("gridnest/node-living/ch//set"), "node-living", "set"));
    TEST_ASSERT_TRUE(proto_match(S("gridnest/node-a/config"), "node-a", "config"));
    TEST_ASSERT_FALSE(proto_match(S("gridnest/node-a/configx"), "node-a", "config"));
}
