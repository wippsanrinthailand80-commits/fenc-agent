// C shim: expose the //export'ed Go callback `goOnLine` as a `fenc_line_cb`.
#include "fenc_agent.h"

// provided by cgo //export (see _cgo_export.h generated at build time)
extern void goOnLine(fenc_str line, void* user_data);

fenc_line_cb fenc_go_line_cb(void) { return &goOnLine; }
