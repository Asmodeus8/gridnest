#include "pzem_port.h"

#include "driver/uart.h"
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"

static int s_uart = -1;
static SemaphoreHandle_t s_lock;

esp_err_t pzem_port_init(int uart, int tx_pin, int rx_pin)
{
    const uart_config_t cfg = {
        .baud_rate = 9600,
        .data_bits = UART_DATA_8_BITS,
        .parity = UART_PARITY_DISABLE,
        .stop_bits = UART_STOP_BITS_1,
        .flow_ctrl = UART_HW_FLOWCTRL_DISABLE,
        .source_clk = UART_SCLK_DEFAULT,
    };
    ESP_ERROR_CHECK(uart_driver_install(uart, 256, 0, 0, NULL, 0));
    ESP_ERROR_CHECK(uart_param_config(uart, &cfg));
    ESP_ERROR_CHECK(uart_set_pin(uart, tx_pin, rx_pin, UART_PIN_NO_CHANGE, UART_PIN_NO_CHANGE));
    s_lock = xSemaphoreCreateMutex();
    s_uart = uart;
    return ESP_OK;
}

static int transact(const uint8_t *req, size_t req_len, uint8_t *resp, size_t resp_len)
{
    xSemaphoreTake(s_lock, portMAX_DELAY);
    uart_flush_input(s_uart);
    uart_write_bytes(s_uart, req, req_len);
    uart_wait_tx_done(s_uart, pdMS_TO_TICKS(50));
    int got = 0;
    TickType_t deadline = xTaskGetTickCount() + pdMS_TO_TICKS(300);
    while (got < (int)resp_len && xTaskGetTickCount() < deadline) {
        int n = uart_read_bytes(s_uart, resp + got, resp_len - got, pdMS_TO_TICKS(30));
        if (n > 0) {
            got += n;
            if (got >= 5 && (resp[1] & 0x80)) {
                break;
            }
        }
    }
    vTaskDelay(pdMS_TO_TICKS(20));
    xSemaphoreGive(s_lock);
    return got;
}

pzem_status_t pzem_port_read(uint8_t addr, pzem_reading_t *out)
{
    uint8_t req[PZEM_READ_REQ_LEN], resp[PZEM_READ_RESP_LEN];
    pzem_build_read(addr, req);
    int n = transact(req, sizeof(req), resp, sizeof(resp));
    return pzem_parse_read(addr, resp, n, out);
}

esp_err_t pzem_port_reset_energy(uint8_t addr)
{
    uint8_t req[PZEM_RESET_REQ_LEN], resp[PZEM_RESET_REQ_LEN];
    pzem_build_reset_energy(addr, req);
    int n = transact(req, sizeof(req), resp, sizeof(resp));
    return n == PZEM_RESET_REQ_LEN && resp[1] == 0x42 ? ESP_OK : ESP_FAIL;
}

esp_err_t pzem_port_set_addr(uint8_t current, uint8_t next)
{
    uint8_t req[PZEM_SETADDR_REQ_LEN], resp[PZEM_SETADDR_REQ_LEN];
    pzem_build_set_addr(current, next, req);
    int n = transact(req, sizeof(req), resp, sizeof(resp));
    return n == PZEM_SETADDR_REQ_LEN && resp[1] == 0x06 && resp[5] == next ? ESP_OK : ESP_FAIL;
}
