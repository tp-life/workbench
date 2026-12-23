import type { ComponentType } from 'react'

/*
 * Distribution pieces of the shell frame: the brand mark at the top of the rail, extra top bar trays
 * (left of the task tray) and a bar under the whole shell (desktop only).
 */
export interface ShellFrame {
  Logo?: ComponentType<{ size?: number; className?: string }>
  TopBarTrays?: ComponentType
  BottomBar?: ComponentType
}

function DefaultLogo({ size = 36, className = '' }: { size?: number; className?: string }) {
  return (
    <span
      aria-hidden
      style={{ width: size, height: size }}
      className={`inline-flex items-center justify-center rounded-xl bg-primary text-[15px] font-bold text-white ${className}`}
    >
      W
    </span>
  )
}

let frame: ShellFrame = {}

export function configureShellFrame(f: ShellFrame) {
  frame = { ...frame, ...f }
}

export function shellFrame(): Required<Pick<ShellFrame, 'Logo'>> & ShellFrame {
  return { Logo: DefaultLogo, ...frame }
}
