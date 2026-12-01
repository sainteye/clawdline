#include "textflag.h"

TEXT ·accessibilityProbeAddr(SB), NOSPLIT, $0-8
	MOVD $accessibilityProbe<>(SB), R0
	MOVD R0, ret+0(FP)
	RET

TEXT ·screenRecordingProbeAddr(SB), NOSPLIT, $0-8
	MOVD $screenRecordingProbe<>(SB), R0
	MOVD R0, ret+0(FP)
	RET

TEXT accessibilityProbe<>(SB), NOSPLIT, $0-0
	JMP axIsProcessTrusted(SB)

TEXT screenRecordingProbe<>(SB), NOSPLIT, $0-0
	JMP cgPreflightScreenCaptureAccess(SB)
