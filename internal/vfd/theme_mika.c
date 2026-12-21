#include "themes.h"

#include <stdint.h>
#include <string.h>

#include "vfd.h"

// A custom 5x7 dot-matrix face for the four letters in the MIKA theme.
// Each entry is one column, with bit 0 at the top of the display.
static const uint8_t mika_glyphs[4][GRID_SIZE] = {
    // M
    {0x7f, 0x02, 0x0c, 0x02, 0x7f},
    // I
    {0x41, 0x41, 0x7f, 0x41, 0x41},
    // K
    {0x7f, 0x08, 0x14, 0x22, 0x41},
    // A
    {0x7e, 0x09, 0x09, 0x09, 0x7e},
};

void mika_monitor(void) {
    memset(vram, 0, sizeof(vram));

    // Use grids 1, 3, 5 and 7 in the human-facing numbering, leaving one
    // completely blank grid between adjacent letters.
    memcpy(vram[0], mika_glyphs[0], GRID_SIZE);
    memcpy(vram[2], mika_glyphs[1], GRID_SIZE);
    memcpy(vram[4], mika_glyphs[2], GRID_SIZE);
    memcpy(vram[6], mika_glyphs[3], GRID_SIZE);

    vfd_update_all_vram();
    vfd_display_all_vram();
}
