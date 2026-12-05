#include "unity.h"

void setUp(void) {}
void tearDown(void) {}

void test_read_request_matches_datasheet(void);
void test_reset_request_matches_datasheet(void);
void test_set_address_frame(void);
void test_parse_scales_and_word_order(void);
void test_parse_rejects_corruption(void);
void test_parse_exception_and_range(void);
void test_meter_json(void);
void test_status_json_escapes(void);
void test_parse_config_from_hub(void);
void test_parse_config_ignores_nested_keys_and_order(void);
void test_parse_config_rejects_bad_input(void);
void test_parse_ota(void);
void test_parse_switch(void);
void test_topics(void);
void test_boot_state_is_failsafe(void);
void test_command_and_trip_needs_two_samples(void);
void test_no_trip_limit_means_no_trip(void);
void test_failsafe_after_link_loss(void);
void test_link_flap_resets_timer(void);
void test_tripped_failsafe_channel_stays_off(void);
void test_mains_debounce(void);

int main(void)
{
    UNITY_BEGIN();
    RUN_TEST(test_read_request_matches_datasheet);
    RUN_TEST(test_reset_request_matches_datasheet);
    RUN_TEST(test_set_address_frame);
    RUN_TEST(test_parse_scales_and_word_order);
    RUN_TEST(test_parse_rejects_corruption);
    RUN_TEST(test_parse_exception_and_range);
    RUN_TEST(test_meter_json);
    RUN_TEST(test_status_json_escapes);
    RUN_TEST(test_parse_config_from_hub);
    RUN_TEST(test_parse_config_ignores_nested_keys_and_order);
    RUN_TEST(test_parse_config_rejects_bad_input);
    RUN_TEST(test_parse_ota);
    RUN_TEST(test_parse_switch);
    RUN_TEST(test_topics);
    RUN_TEST(test_boot_state_is_failsafe);
    RUN_TEST(test_command_and_trip_needs_two_samples);
    RUN_TEST(test_no_trip_limit_means_no_trip);
    RUN_TEST(test_failsafe_after_link_loss);
    RUN_TEST(test_link_flap_resets_timer);
    RUN_TEST(test_tripped_failsafe_channel_stays_off);
    RUN_TEST(test_mains_debounce);
    return UNITY_END();
}
