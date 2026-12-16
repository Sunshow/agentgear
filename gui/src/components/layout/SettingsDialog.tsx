import { useState, useEffect } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import { toast } from 'sonner'
import {
  ResizableDialog,
  ResizableDialogContent,
  ResizableDialogHeader,
  ResizableDialogBody,
  ResizableDialogFooter,
  ResizableDialogTitle,
} from '../ui/resizable-dialog'
import { Input, Checkbox, Button } from '../ui/dialog'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '../ui/tabs'
import { useConnectionStore, detectDefaultApiUrl } from '../../store/connection-store'
import { useAuthStore } from '../../store/auth-store'
import { apiFetch } from '../../lib/api-client'

interface SettingsDialogProps {
  open: boolean
  onClose: () => void
}

export function SettingsDialog({ open, onClose }: SettingsDialogProps) {
  const { apiUrl, setApiUrl, connect } = useConnectionStore()
  const { setSessionToken } = useAuthStore()

  const [activeTab, setActiveTab] = useState<'general' | 'security'>('general')

  // General tab state
  const [urlInput, setUrlInput] = useState(apiUrl)
  const [sessionLogEnabled, setSessionLogEnabled] = useState(false)
  const [loadingLogStatus, setLoadingLogStatus] = useState(false)
  const [savingGeneral, setSavingGeneral] = useState(false)

  // Security tab state
  const [serverAuthActive, setServerAuthActive] = useState(false)
  const [authEnabledInput, setAuthEnabledInput] = useState(false)
  const [authUsername, setAuthUsername] = useState('admin')
  const [hasPassword, setHasPassword] = useState(false)
  const [hasToken, setHasToken] = useState(false)
  const [sessionTTLHours, setSessionTTLHours] = useState(168)
  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [newToken, setNewToken] = useState('')
  const [clearToken, setClearToken] = useState(false)
  const [showSecrets, setShowSecrets] = useState(false)
  const [authError, setAuthError] = useState<string | null>(null)
  const [savingAuth, setSavingAuth] = useState(false)

  useEffect(() => {
    if (!open) return
    setUrlInput(apiUrl)
    setCurrentPassword('')
    setNewPassword('')
    setNewToken('')
    setClearToken(false)
    setAuthError(null)

    setLoadingLogStatus(true)
    apiFetch(`${apiUrl}/api/session-log`)
      .then((r) => r.json())
      .then((data) => {
        if (typeof data?.enabled === 'boolean') {
          setSessionLogEnabled(data.enabled)
        }
      })
      .catch(() => {})
      .finally(() => setLoadingLogStatus(false))

    apiFetch(`${apiUrl}/api/auth/settings`)
      .then((r) => r.json())
      .then((data) => {
        if (data && typeof data.enabled === 'boolean') {
          setServerAuthActive(data.enabled)
          setAuthEnabledInput(data.enabled)
          setAuthUsername(data.username || 'admin')
          setHasPassword(Boolean(data.has_password))
          setHasToken(Boolean(data.has_token))
          setSessionTTLHours(data.session_ttl_hours || 168)
        }
      })
      .catch(() => {})
  }, [open, apiUrl])

  const handleResetAutoOrigin = () => {
    if (typeof window !== 'undefined') {
      window.localStorage.removeItem('agentgear_api_url')
    }
    setUrlInput(detectDefaultApiUrl())
  }

  const handleSubmitGeneral = async (e: React.FormEvent) => {
    e.preventDefault()
    setSavingGeneral(true)
    const targetUrl = urlInput.trim().replace(/\/+$/, '') || 'http://localhost:9001'
    if (targetUrl !== apiUrl) {
      setApiUrl(targetUrl)
      setTimeout(() => {
        useConnectionStore.getState().connect()
      }, 50)
    } else {
      connect()
    }

    try {
      await apiFetch(`${targetUrl}/api/session-log`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled: sessionLogEnabled }),
      })
      toast.success('General settings updated')
    } catch {
      toast.error('Updated API URL, but could not reach /api/session-log')
    } finally {
      setSavingGeneral(false)
      onClose()
    }
  }

  const handleSubmitSecurity = async (e: React.FormEvent) => {
    e.preventDefault()
    setSavingAuth(true)
    setAuthError(null)

    try {
      const res = await apiFetch(`${apiUrl}/api/auth/settings`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          current_password: currentPassword,
          enabled: authEnabledInput,
          username: authUsername,
          new_password: newPassword,
          new_token: newToken,
          clear_token: clearToken,
          session_ttl_hours: sessionTTLHours,
        }),
      })
      const data = await res.json()
      if (!res.ok) {
        setAuthError(data.error || 'Failed to update security settings')
        setSavingAuth(false)
        return
      }

      if (authEnabledInput && data.token) {
        setSessionToken(data.token, data.username || authUsername, true)
      } else if (!authEnabledInput) {
        setSessionToken(null, authUsername, false)
      }

      setServerAuthActive(authEnabledInput)
      setCurrentPassword('')
      setNewPassword('')
      setNewToken('')
      setClearToken(false)
      toast.success('Security settings saved to config.yaml')
      onClose()
    } catch (err) {
      setAuthError(err instanceof Error ? err.message : 'Failed to update security settings')
    } finally {
      setSavingAuth(false)
    }
  }

  return (
    <ResizableDialog open={open} onOpenChange={(o) => !o && onClose()}>
      <ResizableDialogContent defaultWidth={500} defaultHeight={540} minWidth={420} minHeight={440}>
        <ResizableDialogHeader>
          <ResizableDialogTitle>WebUI &amp; Security Settings</ResizableDialogTitle>
        </ResizableDialogHeader>
        <ResizableDialogBody>
          <Tabs
            value={activeTab}
            onValueChange={(v) => setActiveTab(v as 'general' | 'security')}
            className="w-full"
          >
            <TabsList className="mb-4 grid w-full grid-cols-2">
              <TabsTrigger value="general">Connection &amp; Logs</TabsTrigger>
              <TabsTrigger value="security">Security &amp; Auth</TabsTrigger>
            </TabsList>

            <TabsContent value="general">
              <form id="settings-general-form" onSubmit={handleSubmitGeneral} className="space-y-4">
                <div className="space-y-1.5">
                  <Input
                    label="AgentGear Management API URL"
                    value={urlInput}
                    onChange={(e) => setUrlInput(e.target.value)}
                    placeholder="http://localhost:9001"
                    required
                  />
                  <div className="flex items-center justify-between text-xs text-muted-foreground">
                    <span>Embedded WebUI auto-detects same-origin port (default 9001).</span>
                    <button
                      type="button"
                      onClick={handleResetAutoOrigin}
                      className="text-primary hover:underline"
                    >
                      Reset to Auto
                    </button>
                  </div>
                </div>

                <div className="rounded-md border bg-muted/20 p-3 space-y-1.5">
                  <Checkbox
                    label={
                      loadingLogStatus
                        ? 'Enable Full Session Body Logging (Loading...)'
                        : 'Enable Full Session Body Logging'
                    }
                    checked={sessionLogEnabled}
                    onChange={setSessionLogEnabled}
                  />
                  <p className="text-xs text-muted-foreground">
                    Writes full request/response payloads to disk under <code>logs/sessions/</code>.
                    Disable in production to save disk I/O.
                  </p>
                </div>
              </form>
            </TabsContent>

            <TabsContent value="security">
              <form id="settings-security-form" onSubmit={handleSubmitSecurity} className="space-y-3.5">
                <div className="flex items-center justify-between rounded-md border bg-muted/20 p-3">
                  <Checkbox
                    label="Enable WebUI & Management API Authentication"
                    checked={authEnabledInput}
                    onChange={setAuthEnabledInput}
                  />
                  <button
                    type="button"
                    onClick={() => setShowSecrets((v) => !v)}
                    className="inline-flex items-center gap-1 rounded px-2 py-1 text-xs text-muted-foreground hover:bg-accent"
                  >
                    {showSecrets ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                    {showSecrets ? 'Hide' : 'Show'}
                  </button>
                </div>

                {serverAuthActive && (
                  <Input
                    label="Current Password or Token (Required to Modify)"
                    type={showSecrets ? 'text' : 'password'}
                    value={currentPassword}
                    onChange={(e) => setCurrentPassword(e.target.value)}
                    placeholder="Verify current password or static token..."
                    required
                  />
                )}

                <div className="grid grid-cols-3 gap-3">
                  <div className="col-span-2">
                    <Input
                      label="Admin Username"
                      value={authUsername}
                      onChange={(e) => setAuthUsername(e.target.value)}
                      placeholder="admin"
                      required
                    />
                  </div>
                  <Input
                    label="Session TTL (h)"
                    type="number"
                    min={1}
                    value={sessionTTLHours}
                    onChange={(e) => setSessionTTLHours(parseInt(e.target.value, 10) || 168)}
                    required
                  />
                </div>

                <Input
                  label={hasPassword ? 'New Password (leave empty to keep existing)' : 'Set Password'}
                  type={showSecrets ? 'text' : 'password'}
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  placeholder={hasPassword ? '•••••••• (unchanged if empty)' : 'Enter admin password...'}
                  required={authEnabledInput && !hasPassword && !hasToken && !newToken.trim()}
                />

                <div className="space-y-1.5">
                  <Input
                    label={
                      hasToken
                        ? 'Static API Token (leave empty to keep existing)'
                        : 'Optional Static API Token'
                    }
                    type={showSecrets ? 'text' : 'password'}
                    value={newToken}
                    onChange={(e) => setNewToken(e.target.value)}
                    placeholder={hasToken ? '•••••••• (unchanged if empty)' : 'Optional static Bearer token...'}
                    disabled={clearToken}
                  />
                  {hasToken && (
                    <Checkbox
                      label="Remove existing static API token"
                      checked={clearToken}
                      onChange={setClearToken}
                    />
                  )}
                </div>

                {authError && <p className="text-xs text-red-500">{authError}</p>}
              </form>
            </TabsContent>
          </Tabs>
        </ResizableDialogBody>
        <ResizableDialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          {activeTab === 'general' ? (
            <Button type="submit" form="settings-general-form" disabled={savingGeneral}>
              {savingGeneral ? 'Applying...' : 'Apply'}
            </Button>
          ) : (
            <Button type="submit" form="settings-security-form" disabled={savingAuth}>
              {savingAuth ? 'Saving...' : 'Save Security'}
            </Button>
          )}
        </ResizableDialogFooter>
      </ResizableDialogContent>
    </ResizableDialog>
  )
}
