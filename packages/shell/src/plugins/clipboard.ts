/**
 * Copies text to the clipboard. navigator.clipboard only exists in secure contexts (HTTPS or
 * localhost): on a panel reached over plain HTTP it is undefined, so fall back to execCommand.
 * Never rejects; resolves false when both paths fail.
 */
export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // fall through to the legacy path
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

export const COPY_FAILED = '复制失败，请手动选择文本复制'
