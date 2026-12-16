import { useEffect } from 'react'
import { MainWindow } from './components/layout/MainWindow'
import { LoginView } from './components/auth/LoginView'
import { Toaster } from 'sonner'
import { initTheme } from './store/theme-store'
import { useConnectionStore } from './store/connection-store'
import { useAuthStore } from './store/auth-store'

function App() {
  const apiUrl = useConnectionStore((s) => s.apiUrl)
  const { checking, authEnabled, authenticated, checkStatus } = useAuthStore()

  useEffect(() => {
    initTheme()
  }, [])

  useEffect(() => {
    let active = true
    checkStatus(apiUrl).then((isAuthed) => {
      if (!active) return
      if (isAuthed) {
        useConnectionStore.getState().connect()
      } else {
        useConnectionStore.getState().disconnect()
      }
    })
    return () => {
      active = false
    }
  }, [apiUrl, checkStatus])

  return (
    <>
      {checking ? (
        <div className="flex h-screen w-full items-center justify-center bg-background text-sm text-muted-foreground">
          Checking authentication...
        </div>
      ) : authEnabled && !authenticated ? (
        <LoginView />
      ) : (
        <MainWindow />
      )}
      <Toaster position="bottom-right" />
    </>
  )
}

export default App
