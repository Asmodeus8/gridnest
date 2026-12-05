idf_component_register(SRCS "pzem.c" "pzem_port.c"
                       INCLUDE_DIRS "include"
                       PRIV_REQUIRES esp_driver_uart freertos)
