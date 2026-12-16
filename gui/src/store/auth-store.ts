import { create } from 'zustand'

const AUTH_TOKEN_STORAGE_KEY = 'agentgear_auth_token'

function loadStoredToken(): string | null {
  if (typeof window === 'undefined') return null
  const val = window.localStorage.getItem(AUTH_TOKEN_STORAGE_KEY)
  return val && val.trim() ? val.trim() : null
}

function saveStoredToken(token: string | null) {
  if (typeof window === 'undefined') return
  if (token && token.trim()) {
    window.localStorage.setItem(AUTH_TOKEN_STORAGE_KEY, token.trim())
  } else {
    window.localStorage.removeItem(AUTH_TOKEN_STORAGE_KEY)
  }
}

interface AuthState {
  checking: boolean
  authEnabled: boolean
  authenticated: boolean
  hasPassword: boolean
  hasToken: boolean
  username: string
  token: string | null
  error: string | null

  checkStatus: (apiUrl: string) => Promise<boolean>
  loginWithPassword: (apiUrl: string, username: string, password: string) => Promise<boolean>
  loginWithToken: (apiUrl: string, accessToken: string) => Promise<boolean>
  logout: (apiUrl: string) => Promise<void>
  markUnauthorized: () => void
  setSessionToken: (token: string | null, username?: string, authEnabled?: boolean) => void
}

export const useAuthStore = create<AuthState>((set, get) => ({
  checking: true,
  authEnabled: false,
  authenticated: false,
  hasPassword: true,
  hasToken: true,
  username: 'admin',
  token: loadStoredToken(),
  error: null,

  checkStatus: async (apiUrl: string) => {
    set({ checking: true, error: null })
    const token = get().token
    const headers: Record<string, string> = {}
    if (token) {
      headers['Authorization'] = `Bearer ${token}`
    }

    try {
      const res = await fetch(`${apiUrl}/api/auth/status`, {
        headers,
        credentials: 'include',
      })
      if (!res.ok) {
        set({ checking: false, authenticated: false })
        return false
      }
      const data = await res.json()
      const authEnabled = Boolean(data.auth_enabled)
      const authenticated = !authEnabled || Boolean(data.authenticated)
      if (authEnabled && !authenticated && token) {
        saveStoredToken(null)
      }
      set({
        checking: false,
        authEnabled,
        authenticated,
        hasPassword: data.has_password !== false,
        hasToken: Boolean(data.has_token),
        username: data.username || 'admin',
        token: authEnabled && !authenticated ? null : token,
      })
      return authenticated
    } catch {
      // If server is unreachable, allow UI shell to render in disconnected state
      set({ checking: false, authEnabled: false, authenticated: true })
      return false
    }
  },

  loginWithPassword: async (apiUrl: string, username: string, password: string) => {
    set({ error: null })
    try {
      const res = await fetch(`${apiUrl}/api/auth/login`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ username, password }),
      })
      const data = await res.json()
      if (!res.ok) {
        set({ error: data.error || 'Authentication failed' })
        return false
      }
      const sessionToken = data.token || null
      saveStoredToken(sessionToken)
      set({
        authenticated: true,
        authEnabled: true,
        token: sessionToken,
        username: data.username || username || 'admin',
        error: null,
      })
      return true
    } catch (e) {
      set({ error: e instanceof Error ? e.message : 'Unable to reach AgentGear server' })
      return false
    }
  },

  loginWithToken: async (apiUrl: string, accessToken: string) => {
    set({ error: null })
    try {
      const res = await fetch(`${apiUrl}/api/auth/login`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ token: accessToken }),
      })
      const data = await res.json()
      if (!res.ok) {
        set({ error: data.error || 'Invalid API token' })
        return false
      }
      const sessionToken = data.token || accessToken
      saveStoredToken(sessionToken)
      set({
        authenticated: true,
        authEnabled: true,
        token: sessionToken,
        username: data.username || 'admin',
        error: null,
      })
      return true
    } catch (e) {
      set({ error: e instanceof Error ? e.message : 'Unable to reach AgentGear server' })
      return false
    }
  },

  logout: async (apiUrl: string) => {
    const token = get().token
    const headers: Record<string, string> = {}
    if (token) {
      headers['Authorization'] = `Bearer ${token}`
    }
    try {
      await fetch(`${apiUrl}/api/auth/logout`, {
        method: 'POST',
        headers,
        credentials: 'include',
      })
    } catch {
      // Ignore network errors during logout
    }
    saveStoredToken(null)
    set({ authenticated: false, authEnabled: true, token: null, error: null })
  },

  markUnauthorized: () => {
    saveStoredToken(null)
    set({
      checking: false,
      authEnabled: true,
      authenticated: false,
      token: null,
    })
  },

  setSessionToken: (token, username, authEnabled) => {
    saveStoredToken(token)
    set((state) => ({
      token,
      username: username ?? state.username,
      authEnabled: authEnabled ?? state.authEnabled,
      authenticated: authEnabled === false ? true : Boolean(token) || state.authenticated,
    }))
  },
}))
