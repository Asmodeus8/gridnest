#include "guard.h"
#include "unity.h"

static guard_t g;

static void setup(void)
{
    guard_init(&g, 3, 60000, 0);
    const bool fs[3] = {true, false, false};
    const float trip[3] = {0, 0, 1500};
    guard_set_config(&g, 3, fs, trip);
}

void test_boot_state_is_failsafe(void)
{
    guard_init(&g, 2, 60000, 0);
    TEST_ASSERT_FALSE(g.relay[0]);
    setup();
    guard_tick(&g, 0);
    TEST_ASSERT_TRUE(g.in_failsafe);
}

void test_command_and_trip_needs_two_samples(void)
{
    setup();
    guard_link(&g, true, 0);
    TEST_ASSERT_TRUE(guard_command(&g, 2, true));
    TEST_ASSERT_FALSE(guard_command(&g, 2, true));
    TEST_ASSERT_FALSE(guard_meter(&g, 2, 2400));
    TEST_ASSERT_TRUE(g.relay[2]);
    TEST_ASSERT_FALSE(guard_meter(&g, 2, 1400));
    TEST_ASSERT_FALSE(guard_meter(&g, 2, 2400));
    TEST_ASSERT_TRUE(guard_meter(&g, 2, 2400));
    TEST_ASSERT_FALSE(g.relay[2]);
    TEST_ASSERT_TRUE(g.trip[2]);
    guard_command(&g, 2, true);
    TEST_ASSERT_FALSE(g.trip[2]);
}

void test_no_trip_limit_means_no_trip(void)
{
    setup();
    guard_command(&g, 1, true);
    for (int i = 0; i < 5; i++) TEST_ASSERT_FALSE(guard_meter(&g, 1, 9000));
    TEST_ASSERT_TRUE(g.relay[1]);
}

void test_failsafe_after_link_loss(void)
{
    setup();
    guard_link(&g, true, 0);
    guard_command(&g, 0, false);
    guard_command(&g, 1, true);
    guard_link(&g, false, 1000);
    TEST_ASSERT_FALSE(guard_tick(&g, 60000));
    TEST_ASSERT_TRUE(guard_tick(&g, 61000));
    TEST_ASSERT_TRUE(g.relay[0]);
    TEST_ASSERT_FALSE(g.relay[1]);
    TEST_ASSERT_FALSE(guard_tick(&g, 70000));
}

void test_link_flap_resets_timer(void)
{
    setup();
    guard_link(&g, true, 0);
    guard_command(&g, 1, true);
    guard_link(&g, false, 1000);
    guard_link(&g, true, 50000);
    guard_link(&g, false, 55000);
    TEST_ASSERT_FALSE(guard_tick(&g, 100000));
    TEST_ASSERT_TRUE(g.relay[1]);
    TEST_ASSERT_TRUE(guard_tick(&g, 115000));
}

void test_tripped_failsafe_channel_stays_off(void)
{
    guard_init(&g, 1, 1000, 0);
    const bool fs[1] = {true};
    const float trip[1] = {100};
    guard_set_config(&g, 1, fs, trip);
    guard_link(&g, true, 0);
    guard_command(&g, 0, true);
    guard_meter(&g, 0, 500);
    guard_meter(&g, 0, 500);
    guard_link(&g, false, 10);
    guard_tick(&g, 2000);
    TEST_ASSERT_FALSE(g.relay[0]);
}

void test_mains_debounce(void)
{
    mains_t m = {0};
    TEST_ASSERT_FALSE(mains_update(&m, 20));
    TEST_ASSERT_FALSE(mains_update(&m, 20));
    TEST_ASSERT_TRUE(mains_update(&m, 20));
    TEST_ASSERT_TRUE(m.present);
    for (int i = 0; i < 4; i++) TEST_ASSERT_FALSE(mains_update(&m, 0));
    TEST_ASSERT_FALSE(mains_update(&m, 19));
    for (int i = 0; i < 4; i++) TEST_ASSERT_FALSE(mains_update(&m, 2));
    TEST_ASSERT_TRUE(mains_update(&m, 0));
    TEST_ASSERT_FALSE(m.present);
}
