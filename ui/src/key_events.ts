import { globalEventBus } from "./event_bus";
import { useMainStore } from "./store";

export const initKeyEventListeners = () => {

  const store = useMainStore()
  document.addEventListener("keydown", (event: KeyboardEvent) => {

    if (event.target instanceof HTMLElement && event.target.nodeName === 'INPUT') {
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

  });

}
