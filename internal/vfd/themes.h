#pragma once

#include "worklist.h"

void cpu_monitor(void);
void triple_bar_monitor(void);
void dense_map_monitor(void);
void numeric_map_monitor(void);
void smart_trends_monitor(void);
void smart_numeric_monitor(void);
// Reset animation state on the render thread when entering smart numeric.
void smart_numeric_reset(void);
void mika_monitor(void);
