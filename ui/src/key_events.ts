import { globalEventBus } from "./event_bus";
import { useMainStore } from "./store";

/**
 * Typing must never be read as a shortcut: the copilot's composer, the search
 * bar and every other editable field keep their own keys (space, n, p, arrows).
 * The old check knew only INPUT, so a textarea — the composer — did not count.
 */
export const isTextEntryTarget = (target: EventTarget | null): boolean => {
  if (!(target instanceof HTMLElement)) {
    return false
  }
  if (target.isContentEditable) {
    return true
  }
  return Boolean(target.closest("input, textarea, select, [contenteditable=''], [contenteditable='true'], [role='textbox']"))
}

/** A focused control (a button, a link, a summary) activates on space itself. */
export const isControlTarget = (target: EventTarget | null): boolean => {
  if (!(target instanceof HTMLElement)) {
    return false
  }
  return Boolean(target.closest("button, a[href], summary, [role='button'], [role='switch'], [role='tab']"))
}

export const initKeyEventListeners = () => {

  const store = useMainStore()
  const onKeyDown = (event: KeyboardEvent) => {

    if (event.defaultPrevented || event.isComposing) {
      return
    }

    if (isTextEntryTarget(event.target)) {
      return
    }

    // space on a focused button (a tool chip, say) is that button's, not the stream's
    if (event.code === 'Space' && isControlTarget(event.target)) {
      return
    }

    // Cmd/Ctrl/Alt+key belongs to the browser or the OS, not to a bare shortcut
    if (event.metaKey || event.ctrlKey || event.altKey) {
      return
    }

    if (store.drawer.row) {
      if (event.code === 'Escape') {
        store.closeLogDrawer()
        return
      }

      if (event.code === 'ArrowUp') {
        event.preventDefault()
        store.openLogDrawer(store.drawer.row, -1)
        return
      }

      if (event.code === 'ArrowDown') {
        event.preventDefault()
        store.openLogDrawer(store.drawer.row, 1)
        return
      }
    }
    // n / p: jump to the next / previous marked line, unfiltered context
    if (!store.modalShow
      && (event.code === 'KeyN' || event.code === 'KeyP')) {
      event.preventDefault()
      globalEventBus.emit('jump-marked', event.code === 'KeyN' ? 1 : -1)
      return
    }
    if (!store.modalShow
      && event.code === 'Space') {
      event.preventDefault()
      if (store.receiveStatus === 'paused') {
        store.changeReceiveStatus('following')
      } else {
        store.changeReceiveStatus('paused')
      }
      return
    }

  }

  document.addEventListener("keydown", onKeyDown)
  return () => document.removeEventListener("keydown", onKeyDown)
}
