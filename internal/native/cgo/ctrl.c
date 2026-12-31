#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/un.h>
#include <sys/socket.h>
#include <errno.h>
#include <unistd.h>
#include <pthread.h>
#include <stdint.h>
#include <fcntl.h>
#include "video.h"
#include "edid.h"
#include "ctrl.h"
#include "log.h"
#include "log_handler.h"

// Format detection and capture can report concurrently. Serialize each
// snapshot through the callback; the Go receiver never waits for IPC here.
static pthread_mutex_t state_mutex = PTHREAD_MUTEX_INITIALIZER;
static xkvm_video_state_t state;
xkvm_video_state_handler_t *video_state_handler = NULL;
xkvm_video_handler_t *video_handler = NULL;


void xkvm_set_log_handler(xkvm_log_handler_t *handler) {
    log_set_handler(handler);
}

void xkvm_set_video_handler(xkvm_video_handler_t *handler) {
    video_handler = handler;
}

void video_report_format(bool ready, const char *error, u_int16_t width, u_int16_t height, double frame_per_second)
{
    pthread_mutex_lock(&state_mutex);
    state.streaming = video_get_streaming_status();
    state.ready = ready;
    state.error = error;
    state.width = width;
    state.height = height;
    state.frame_per_second = frame_per_second;
    if (video_state_handler != NULL) {
        (*video_state_handler)(&state);
    }
    pthread_mutex_unlock(&state_mutex);
}

void video_send_format_report() {
    pthread_mutex_lock(&state_mutex);
    state.streaming = video_get_streaming_status();
    if (video_state_handler != NULL) {
        (*video_state_handler)(&state);
    }
    pthread_mutex_unlock(&state_mutex);
}

int video_send_frame(const uint8_t *frame, ssize_t len, const xkvm_frame_timing_t *timing)
{
    if (video_handler != NULL) {
        (*video_handler)(frame, len, timing);
    } else {
        log_error("video handler is not set");
    }
    return 0;
}

/**
 * @brief Convert a hexadecimal string to an array of uint8_t bytes
 *
 * @param hex_str The input hexadecimal string
 * @param bytes The output byte array (must be pre-allocated)
 * @param max_len The maximum number of bytes that can be stored in the output array
 * @return int The number of bytes converted, or -1 on error
 */
int hex_to_bytes(const char *hex_str, uint8_t *bytes, size_t max_len)
{
    size_t hex_len = strnlen(hex_str, 4096);
    if (hex_len % 2 != 0 || hex_len / 2 > max_len)
    {
        return -1; // Invalid input length or insufficient output buffer
    }

    for (size_t i = 0; i < hex_len; i += 2)
    {
        char byte_str[3] = {hex_str[i], hex_str[i + 1], '\0'};
        char *end_ptr;
        long value = strtol(byte_str, &end_ptr, 16);

        if (*end_ptr != '\0' || value < 0 || value > 255)
        {
            return -1; // Invalid hexadecimal value
        }

        bytes[i / 2] = (uint8_t)value;
    }

    return hex_len / 2;
}

/**
 * @brief Convert an array of uint8_t bytes to a hexadecimal string, user must free the returned string
 *
 * @param bytes The input byte array
 * @param len The number of bytes in the input array
 * @return char* The output hexadecimal string (dynamically allocated, must be freed by the caller), or NULL on error
 */
const char *bytes_to_hex(const uint8_t *bytes, size_t len)
{
    if (bytes == NULL || len == 0)
    {
        return NULL;
    }

    char *hex_str = malloc(2 * len + 1); // Each byte becomes 2 hex chars, plus null terminator
    if (hex_str == NULL)
    {
        return NULL; // Memory allocation failed
    }

    for (size_t i = 0; i < len; i++)
    {
        snprintf(hex_str + (2 * i), 3, "%02x", bytes[i]);
    }

    hex_str[2 * len] = '\0'; // Ensure null termination
    return hex_str;
}

void xkvm_set_video_state_handler(xkvm_video_state_handler_t *handler) {
    video_state_handler = handler;
}

int xkvm_video_start(void) {
    return video_start_streaming();
}

void xkvm_video_stop() {
    video_stop_streaming();
}

int xkvm_video_set_rate_control(int32_t kbps, bool cbr, int32_t gop, int32_t max_reencode) {
    return video_set_rate_control(kbps, cbr, gop, max_reencode);
}

int32_t xkvm_video_get_bitrate_kbps(void) {
    return video_get_bitrate_kbps();
}

int xkvm_video_set_encoder(int32_t encoder) {
    return video_set_encoder(encoder);
}

int32_t xkvm_video_get_encoder() {
    return video_get_encoder();
}

int xkvm_video_set_edid(const char *edid_hex) {
    uint8_t edid[256];
    int edid_len = hex_to_bytes(edid_hex, edid, 256);
    if (edid_len < 0) {
        return -1;
    }
    return set_edid(edid, edid_len);
}

char *xkvm_video_get_edid_hex() {
    uint8_t edid[256];
    int edid_len = get_edid(edid, 256);
    if (edid_len < 0) {
        return NULL;
    }
    return (char *)bytes_to_hex(edid, edid_len);
}

char *xkvm_video_log_status() {
    return (char *)videoc_log_status();
}

int xkvm_video_init(int32_t kbps) {
    return video_init(kbps);
}

void xkvm_video_shutdown() {
    video_shutdown();
}

void xkvm_crash() {
    // let's call a function that will crash the program
    int* p = 0;
    *p = 0;
}
