idf_component_register(SRCS "app_main.c" "net.c" "link.c" "ota.c" "hw.c" "settings.c"
                       INCLUDE_DIRS "."
                       PRIV_REQUIRES pzem proto guard nvs_flash esp_wifi esp_eth esp_netif esp_event
                                     esp_driver_gpio esp_http_client app_update esp_timer console
                                     esp_app_format mbedtls esp_partition)
