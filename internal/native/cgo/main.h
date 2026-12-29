#ifndef XKVM_NATIVE_MAIN_H
#define XKVM_NATIVE_MAIN_H

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <errno.h>
#include "ctrl.h"

void xkvm_c_log_handler(int level, const char *filename, const char *funcname, int line, const char *message);
void xkvm_video_handler(const uint8_t *frame, ssize_t len, const xkvm_frame_timing_t *timing);
void xkvm_video_state_handler(xkvm_video_state_t *state);

#endif