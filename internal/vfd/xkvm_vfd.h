#pragma once

#include <stdbool.h>
#include <stdint.h>

enum {
    XKVM_VFD_THEME_NUMERIC,
    XKVM_VFD_THEME_SMART_TRENDS,
    XKVM_VFD_THEME_DENSE,
    XKVM_VFD_THEME_TRIPLE_BAR,
    XKVM_VFD_THEME_CPU,
    XKVM_VFD_THEME_SMART_NUMERIC,
    XKVM_VFD_THEME_MIKA,
};

typedef struct {
    int metric;
    double value;
    uint8_t levels[7];
} xkvm_vfd_smart_trend_t;

typedef struct {
    double cpu_util;
    double ram_util;
    double gpu_util;
    double cpu_temp;
    double gpu_temp;
    double net_rx_bytes;
    double net_tx_bytes;
    int uptime_sec;
    int failed_units;
    bool connected;
} xkvm_vfd_host_metrics_t;

int xkvm_vfd_init(const char* device_path);
void xkvm_vfd_shutdown(void);
void xkvm_vfd_update_host_metrics(const xkvm_vfd_host_metrics_t* metrics);
void xkvm_vfd_set_theme(int theme);
void xkvm_vfd_update_smart_trends(const xkvm_vfd_smart_trend_t* trends);
