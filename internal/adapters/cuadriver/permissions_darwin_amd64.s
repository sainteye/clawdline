#include "textflag.h"

TEXT ·accessibilityProbeAddr(SB), NOSPLIT, $0-8
	MOVQ $accessibilityProbe<>(SB), AX
	MOVQ AX, ret+0(FP)
	RET

TEXT ·screenRecordingProbeAddr(SB), NOSPLIT, $0-8
	MOVQ $screenRecordingProbe<>(SB), AX
	MOVQ AX, ret+0(FP)
	RET

TEXT accessibilityProbe<>(SB), NOSPLIT, $0-0
	JMP axIsProcessTrusted(SB)

TEXT screenRecordingProbe<>(SB), NOSPLIT, $0-0
	JMP cgPreflightScreenCaptureAccess(SB)
