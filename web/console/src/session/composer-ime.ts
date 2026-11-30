interface CompositionInputEventLike {
  isComposing?: boolean
  inputType?: string
}

function isCompositionInput(composing: boolean, event?: CompositionInputEventLike | null): boolean {
  if (composing) return true
  // A final input may still have insertCompositionText as its type after compositionend.
  return event?.isComposing ?? event?.inputType === "insertCompositionText"
}

export function createComposerCompositionHandlers(opts: {
  composing: { current: boolean }
  onChanged: () => void
  onStart?: () => void
}) {
  return {
    onInput(event?: CompositionInputEventLike | null) {
      if (!isCompositionInput(opts.composing.current, event)) opts.onChanged()
    },
    onCompositionStart() {
      opts.composing.current = true
      opts.onStart?.()
    },
    onCompositionEnd() {
      opts.composing.current = false
      opts.onChanged()
    },
    onBlur() {
      if (!opts.composing.current) return
      opts.composing.current = false
      opts.onChanged()
    },
  }
}
