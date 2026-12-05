#pragma once

#include "esp_err.h"
#include "pzem.h"

esp_err_t pzem_port_init(int uart, int tx_pin, int rx_pin);
pzem_status_t pzem_port_read(uint8_t addr, pzem_reading_t *out);
esp_err_t pzem_port_reset_energy(uint8_t addr);
esp_err_t pzem_port_set_addr(uint8_t current, uint8_t next);
