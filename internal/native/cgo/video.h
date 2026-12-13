#ifndef VIDEO_DAEMON_VIDEO_H
#define VIDEO_DAEMON_VIDEO_H

#include <stdbool.h>
#include <stdint.h>

/**
 * @brief Initialize the video subsystem
 *
 * @return int 0 on success, -1 on failure
 */
int video_init(float quality_factor);

/**
 * @brief Shutdown the video subsystem
 */
void video_shutdown();

/**
 * @brief Run the detect format thread
 *
 * @param arg The argument to pass to the thread
 * @return void* The result of the thread
 */
void *run_detect_format(void *arg);

/**
 * @brief Start the video streaming
 */
void video_start_streaming();

/**
 * @brief Stop the video streaming
 */
void video_stop_streaming();

/**
 * @brief Get the streaming status of the video
 *
 * @return uint8_t 1 if the video streaming is active, 2 if the video streaming is stopping, 0 otherwise
 */
uint8_t video_get_streaming_status();

/**
 * @brief Update rate control and GOP in a single restart
 *
 * @param factor Bitrate cap (VBR) or target (CBR), in kbps.
 * @param cbr Use constant bitrate.
 * @param gop Keyframe interval in frames.
 * @param max_reencode Maximum additional encoding attempts (0-3).
 */
int video_set_rate_control(float factor, bool cbr, int32_t gop, int32_t max_reencode);

/**
 * @brief Get the quality factor of the video
 *
 * @return float The quality factor of the video
 */
float video_get_quality_factor();

/**
 * @brief Set the encoder type for the video
 *
 * @param encoder The encoder type (0=H.264, 1=H.265)
 */
void video_set_encoder(int32_t encoder);

/**
 * @brief Get the encoder type for the video
 *
 * @return int32_t The encoder type (0=H.264, 1=H.265)
 */
int32_t video_get_encoder();

#endif //VIDEO_DAEMON_VIDEO_H
