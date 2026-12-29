#ifndef VIDEO_DAEMON_CTRL_H
#define VIDEO_DAEMON_CTRL_H

#include <stdbool.h>
#include <stdint.h>
#include <sys/types.h>

typedef struct
{
    bool ready;
    uint8_t streaming;
    const char *error;
    u_int16_t width;
    u_int16_t height;
    double frame_per_second;
} xkvm_video_state_t;

typedef struct {
    uint64_t capture_us;
    uint64_t submitted_us;
    uint64_t encoded_us;
    uint32_t generation;
    int32_t codec;
    int32_t max_reencode;
} xkvm_frame_timing_t;

void xkvm_video_request_idr(void);
typedef void (xkvm_video_state_handler_t)(xkvm_video_state_t *state);
typedef void (xkvm_log_handler_t)(int level, const char *filename, const char *funcname, int line, const char *message);
typedef void (xkvm_video_handler_t)(const uint8_t *frame, ssize_t len, const xkvm_frame_timing_t *timing);

void xkvm_set_log_handler(xkvm_log_handler_t *handler);
void xkvm_set_video_handler(xkvm_video_handler_t *handler);
void xkvm_set_video_state_handler(xkvm_video_state_handler_t *handler);
void xkvm_crash();

int xkvm_video_init(float quality_factor);
void xkvm_video_shutdown();
void xkvm_video_start();
void xkvm_video_stop();
uint8_t xkvm_video_get_streaming_status();
int xkvm_video_set_rate_control(float factor, bool cbr, int32_t gop, int32_t max_reencode);
float xkvm_video_get_quality_factor();
void xkvm_video_set_encoder(int32_t encoder);
int32_t xkvm_video_get_encoder();
int xkvm_video_set_edid(const char *edid_hex);
char *xkvm_video_get_edid_hex();
char *xkvm_video_log_status();
char *xkvm_video_encoder_status(void);
xkvm_video_state_t *xkvm_video_get_status();

void video_report_format(bool ready, const char *error, u_int16_t width, u_int16_t height, double frame_per_second);
void video_send_format_report();
int video_send_frame(const uint8_t *frame, ssize_t len, const xkvm_frame_timing_t *timing);



#endif //VIDEO_DAEMON_CTRL_H
