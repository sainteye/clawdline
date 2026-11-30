/**
 * Guards for IME (e.g. iOS Zhuyin) composition inside the contenteditable composer.
 *
 * Updating React state or rewriting DOM attributes while an input method holds
 * marked text can drop the iOS candidate bar, so input notifications defer
 * until composition ends while placeholder visibility stays in sync.
 */

export interface BlankClassTarget {
  classList: { toggle(token: string, force?: boolean): boolean }
}

export interface CompositionInputEventLike {
  isComposing?: boolean
  inputType?: string
}

export interface KeyboardBarMutationRecordLike {
  target: Node
  addedNodes: ArrayLike<{ nodeType: number }>
}

export function composerBoxClass(text: string, composing: boolean): string {
  return composing || text.trim() ? "msg" : "msg blank"
}

export function syncComposerBlankClass(el: BlankClassTarget | null, text: string, composing: boolean): void {
  el?.classList.toggle("blank", !composing && !text.trim())
}

export function isCompositionInput(composing: boolean, nativeEvent?: CompositionInputEventLike | null): boolean {
  return composing || nativeEvent?.isComposing === true || nativeEvent?.inputType === "insertCompositionText"
}

export function createComposerCompositionHandlers(opts: {
  composing: { current: boolean }
  element: () => BlankClassTarget | null
  readText: () => string
  onChanged: () => void
  onStart?: () => void
}) {
  return {
    onInput(nativeEvent?: CompositionInputEventLike | null) {
      if (isCompositionInput(opts.composing.current, nativeEvent)) return
      opts.onChanged()
    },
    onCompositionStart() {
      opts.composing.current = true
      syncComposerBlankClass(opts.element(), opts.readText(), true)
      opts.onStart?.()
    },
    onCompositionEnd() {
      opts.composing.current = false
      syncComposerBlankClass(opts.element(), opts.readText(), false)
      opts.onChanged()
    },
    onBlur() {
      if (!opts.composing.current) return
      opts.composing.current = false
      syncComposerBlankClass(opts.element(), opts.readText(), false)
      opts.onChanged()
    },
  }
}

export function shouldRefreshKeyboardBar(
  box: Pick<Node, "contains">,
  records: readonly KeyboardBarMutationRecordLike[],
  composing: boolean,
): boolean {
  if (composing) return false
  for (const record of records) {
    if (box.contains(record.target)) continue
    for (let i = 0; i < record.addedNodes.length; i++) {
      if (record.addedNodes[i]?.nodeType === 1) return true
    }
  }
  return false
}
