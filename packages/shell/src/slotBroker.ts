import type { WorkbenchBrokerRuntime } from './broker'

/*
 * The shell's broker as seen by slot hosts and slot hooks. Kept in its own tiny module so the hooks
 * do not pull the slot host components (and the plugin runtime) into a module's chunk.
 */

let shellBroker: WorkbenchBrokerRuntime | null = null

/** Set by the shell: the broker slot hosts and slot hooks read. */
export function setSlotHostBroker(b: WorkbenchBrokerRuntime) {
  shellBroker = b
}

/** The shell's broker, or null outside a workbench shell. */
export function getSlotHostBroker(): WorkbenchBrokerRuntime | null {
  return shellBroker
}
