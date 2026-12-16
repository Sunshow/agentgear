import { useState } from 'react'
import { Lock, KeyRound, Eye, EyeOff, Sun, Moon, Monitor, Server } from 'lucide-react'
import { Input, Button } from '../ui/dialog'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '../ui/tabs'
import { useAuthStore } from '../../store/auth-store'
import { useConnectionStore } from '../../store/connection-store'
import { useThemeStore } from '../../store/theme-store'

export function LoginView() {
  const { loginWithPassword, loginWithToken, error } = useAuthStore()
  const { apiUrl, setApiUrl, connect } = useConnectionStore()
  const { theme, setTheme } = useThemeStore()

  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [accessToken, setAccessToken] = useState('')
  const [showSecret, setShowSecret] = useState(false)
  const [showServerInput, setShowServerInput] = useState(false)
  const [serverInput, setServerInput] = useState(apiUrl)
  const [submitting, setSubmitting] = useState(false)

  const cycleTheme = () => {
    const next = theme === 'system' ? 'light' : theme === 'light' ? 'dark' : 'system'
    setTheme(next)
  }

  const ThemeIcon = theme === 'system' ? Monitor : theme === 'light' ? Sun : Moon

  const applyServerIfChanged = (): string => {
    const cleaned = serverInput.trim().replace(/\/+$/, '') || apiUrl
    if (cleaned !== apiUrl) {
      setApiUrl(cleaned)
    }
    return cleaned
  }

  const handlePasswordLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    setSubmitting(true)
    const targetUrl = applyServerIfChanged()
    const ok = await loginWithPassword(targetUrl, username, password)
    setSubmitting(false)
    if (ok) {
      connect()
    }
  }

  const handleTokenLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    setSubmitting(true)
    const targetUrl = applyServerIfChanged()
    const ok = await loginWithToken(targetUrl, accessToken)
    setSubmitting(false)
    if (ok) {
      connect()
    }
  }

  return (
    <div className="relative flex min-h-screen w-full items-center justify-center bg-background p-4">
      <div className="absolute right-4 top-4 flex items-center gap-2">
        <button
          type="button"
          onClick={() => setShowServerInput((v) => !v)}
          className="flex h-8 items-center gap-1.5 rounded-md border border-border bg-background px-2.5 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
          title="Configure AgentGear API Server URL"
        >
          <Server className="h-3.5 w-3.5" />
          <span className="max-w-[180px] truncate">{apiUrl}</span>
        </button>
        <button
          type="button"
          onClick={cycleTheme}
          className="flex h-8 w-8 items-center justify-center rounded-md border border-border bg-background text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
          title={`Theme: ${theme}`}
        >
          <ThemeIcon className="h-4 w-4" />
        </button>
      </div>

      <div className="w-full max-w-sm rounded-xl border bg-card p-6 shadow-lg">
        <div className="mb-6 flex flex-col items-center text-center">
          <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-full bg-primary/10 text-primary">
            <Lock className="h-5 w-5" />
          </div>
          <h1 className="text-lg font-semibold">AgentGear WebUI</h1>
          <p className="mt-1 text-xs text-muted-foreground">
            Sign in to manage gateways, UA routing rules, and live traffic
          </p>
        </div>

        {showServerInput && (
          <div className="mb-4 rounded-md border bg-muted/20 p-3">
            <Input
              label="Management API Server"
              value={serverInput}
              onChange={(e) => setServerInput(e.target.value)}
              placeholder="http://localhost:9001"
            />
          </div>
        )}

        <Tabs defaultValue="password" className="w-full">
          <TabsList className="mb-4 grid w-full grid-cols-2">
            <TabsTrigger value="password">Password</TabsTrigger>
            <TabsTrigger value="token">API Token</TabsTrigger>
          </TabsList>

          <TabsContent value="password">
            <form onSubmit={handlePasswordLogin} className="space-y-4">
              <Input
                label="Username"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                placeholder="admin"
                autoComplete="username"
                required
              />

              <div className="space-y-1.5">
                <label className="text-sm font-medium">Password</label>
                <div className="relative flex items-center">
                  <input
                    type={showSecret ? 'text' : 'password'}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="Enter password..."
                    autoComplete="current-password"
                    required
                    className="flex h-9 w-full rounded-md border border-input bg-[var(--background)] px-3 py-1 pr-9 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                  />
                  <button
                    type="button"
                    onClick={() => setShowSecret((v) => !v)}
                    className="absolute right-2 rounded p-1 text-muted-foreground hover:text-foreground"
                  >
                    {showSecret ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                  </button>
                </div>
              </div>

              {error && <p className="text-xs text-red-500">{error}</p>}

              <Button type="submit" className="w-full" disabled={submitting}>
                {submitting ? 'Signing in...' : 'Sign In'}
              </Button>
            </form>
          </TabsContent>

          <TabsContent value="token">
            <form onSubmit={handleTokenLogin} className="space-y-4">
              <div className="space-y-1.5">
                <label className="flex items-center gap-1.5 text-sm font-medium">
                  <KeyRound className="h-3.5 w-3.5" />
                  Static Access Token
                </label>
                <div className="relative flex items-center">
                  <input
                    type={showSecret ? 'text' : 'password'}
                    value={accessToken}
                    onChange={(e) => setAccessToken(e.target.value)}
                    placeholder="Enter server.auth.token..."
                    required
                    className="flex h-9 w-full rounded-md border border-input bg-[var(--background)] px-3 py-1 pr-9 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                  />
                  <button
                    type="button"
                    onClick={() => setShowSecret((v) => !v)}
                    className="absolute right-2 rounded p-1 text-muted-foreground hover:text-foreground"
                  >
                    {showSecret ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                  </button>
                </div>
              </div>

              {error && <p className="text-xs text-red-500">{error}</p>}

              <Button type="submit" className="w-full" disabled={submitting}>
                {submitting ? 'Verifying...' : 'Sign In with Token'}
              </Button>
            </form>
          </TabsContent>
        </Tabs>
      </div>
    </div>
  )
}
