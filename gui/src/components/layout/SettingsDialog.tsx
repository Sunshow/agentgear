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

  const [activeTab, setActiveTab] = useState<'general' | 's3' | 'security'>('general')

  // General tab state
  const [urlInput, setUrlInput] = useState(apiUrl)
  const [sessionLogEnabled, setSessionLogEnabled] = useState(false)
  const [loadingLogStatus, setLoadingLogStatus] = useState(false)
  const [savingGeneral, setSavingGeneral] = useState(false)

  // S3 storage tab state
  const [s3Enabled, setS3Enabled] = useState(false)
  const [s3Endpoint, setS3Endpoint] = useState('')
  const [s3Region, setS3Region] = useState('auto')
  const [s3Bucket, setS3Bucket] = useState('')
  const [s3AccessKeyId, setS3AccessKeyId] = useState('')
  const [s3SecretAccessKey, setS3SecretAccessKey] = useState('')
  const [hasS3Secret, setHasS3Secret] = useState(false)
  const [clearS3Secret, setClearS3Secret] = useState(false)
  const [s3Prefix, setS3Prefix] = useState('images/')
  const [s3ForcePathStyle, setS3ForcePathStyle] = useState(false)
  const [s3PublicBaseUrl, setS3PublicBaseUrl] = useState('')
  const [s3PresignExpiryHours, setS3PresignExpiryHours] = useState(24)
  const [s3MaxImageMB, setS3MaxImageMB] = useState(32)
  const [showS3Secret, setShowS3Secret] = useState(false)
  const [s3Error, setS3Error] = useState<string | null>(null)
  const [savingS3, setSavingS3] = useState(false)
  const [testingS3, setTestingS3] = useState(false)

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
    setS3SecretAccessKey('')
    setClearS3Secret(false)
    setS3Error(null)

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

    apiFetch(`${apiUrl}/api/s3/settings`)
      .then((r) => r.json())
      .then((data) => {
        if (data && typeof data.enabled === 'boolean') {
          setS3Enabled(data.enabled)
          setS3Endpoint(data.endpoint || '')
          setS3Region(data.region || 'auto')
          setS3Bucket(data.bucket || '')
          setS3AccessKeyId(data.access_key_id || '')
          setHasS3Secret(Boolean(data.has_secret_access_key))
          setS3Prefix(data.prefix || 'images/')
          setS3ForcePathStyle(Boolean(data.force_path_style))
          setS3PublicBaseUrl(data.public_base_url || '')
          setS3PresignExpiryHours(data.presign_expiry_hours || 24)
          const mb = data.max_image_bytes ? Math.max(1, Math.round(data.max_image_bytes / (1024 * 1024))) : 32
          setS3MaxImageMB(mb)
        }
      })
      .catch(() => {})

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

  const buildS3Payload = () => ({
    enabled: s3Enabled,
    endpoint: s3Endpoint.trim(),
    region: s3Region.trim() || 'auto',
    bucket: s3Bucket.trim(),
    access_key_id: s3AccessKeyId.trim(),
    secret_access_key: s3SecretAccessKey.trim(),
    clear_secret: clearS3Secret,
    prefix: s3Prefix.trim() || 'images/',
    force_path_style: s3ForcePathStyle,
    public_base_url: s3PublicBaseUrl.trim(),
    presign_expiry_hours: Math.max(1, s3PresignExpiryHours || 24),
    max_image_bytes: Math.max(1, s3MaxImageMB || 32) * 1024 * 1024,
  })

  const handleTestS3 = async () => {
    setTestingS3(true)
    setS3Error(null)
    try {
      const res = await apiFetch(`${apiUrl}/api/s3/test`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(buildS3Payload()),
      })
      const data = await res.json()
      if (!res.ok || !data.ok) {
        const msg = data.error || 'S3 connection test failed'
        setS3Error(msg)
        toast.error(msg)
      } else {
        toast.success(data.message || 'S3 bucket connection succeeded')
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to test S3 connection'
      setS3Error(msg)
      toast.error(msg)
    } finally {
      setTestingS3(false)
    }
  }

  const handleSubmitS3 = async (e: React.FormEvent) => {
    e.preventDefault()
    setSavingS3(true)
    setS3Error(null)
    try {
      const res = await apiFetch(`${apiUrl}/api/s3/settings`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(buildS3Payload()),
      })
      const data = await res.json()
      if (!res.ok) {
        setS3Error(data.error || 'Failed to save S3 settings')
        return
      }
      setHasS3Secret(Boolean(data.has_secret_access_key))
      setS3SecretAccessKey('')
      setClearS3Secret(false)
      toast.success('S3 storage settings saved & applied')
      onClose()
    } catch (err) {
      setS3Error(err instanceof Error ? err.message : 'Failed to save S3 settings')
    } finally {
      setSavingS3(false)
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
      <ResizableDialogContent defaultWidth={540} defaultHeight={600} minWidth={440} minHeight={480}>
        <ResizableDialogHeader>
          <ResizableDialogTitle>AgentGear Settings</ResizableDialogTitle>
        </ResizableDialogHeader>
        <ResizableDialogBody>
          <Tabs
            value={activeTab}
            onValueChange={(v) => setActiveTab(v as 'general' | 's3' | 'security')}
            className="w-full"
          >
            <TabsList className="mb-4 grid w-full grid-cols-3">
              <TabsTrigger value="general">Connection &amp; Logs</TabsTrigger>
              <TabsTrigger value="s3">S3 Storage</TabsTrigger>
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

            <TabsContent value="s3">
              <form id="settings-s3-form" onSubmit={handleSubmitS3} className="space-y-3.5">
                <div className="flex items-center justify-between rounded-md border bg-muted/20 p-3">
                  <Checkbox
                    label="Enable S3 Base64 Image Offload (Seedance)"
                    checked={s3Enabled}
                    onChange={setS3Enabled}
                  />
                  <button
                    type="button"
                    onClick={() => setShowS3Secret((v) => !v)}
                    className="inline-flex items-center gap-1 rounded px-2 py-1 text-xs text-muted-foreground hover:bg-accent"
                  >
                    {showS3Secret ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                    {showS3Secret ? 'Hide' : 'Show'}
                  </button>
                </div>

                <Input
                  label="S3 Endpoint URL (Optional for AWS S3)"
                  value={s3Endpoint}
                  onChange={(e) => setS3Endpoint(e.target.value)}
                  placeholder="https://<account_id>.r2.cloudflarestorage.com"
                />

                <div className="grid grid-cols-3 gap-3">
                  <div className="col-span-2">
                    <Input
                      label="Bucket"
                      value={s3Bucket}
                      onChange={(e) => setS3Bucket(e.target.value)}
                      placeholder="my-media-bucket"
                      required={s3Enabled}
                    />
                  </div>
                  <Input
                    label="Region"
                    value={s3Region}
                    onChange={(e) => setS3Region(e.target.value)}
                    placeholder="auto"
                  />
                </div>

                <div className="grid grid-cols-2 gap-3">
                  <Input
                    label="Access Key ID"
                    value={s3AccessKeyId}
                    onChange={(e) => setS3AccessKeyId(e.target.value)}
                    placeholder="Access Key ID"
                    required={s3Enabled}
                  />
                  <Input
                    label={
                      hasS3Secret
                        ? 'Secret Access Key (empty keeps saved)'
                        : 'Secret Access Key'
                    }
                    type={showS3Secret ? 'text' : 'password'}
                    value={s3SecretAccessKey}
                    onChange={(e) => setS3SecretAccessKey(e.target.value)}
                    placeholder={hasS3Secret ? '•••••••• (unchanged)' : 'Secret Access Key'}
                    disabled={clearS3Secret}
                    required={s3Enabled && !hasS3Secret}
                  />
                </div>

                {hasS3Secret && (
                  <Checkbox
                    label="Clear saved Secret Access Key"
                    checked={clearS3Secret}
                    onChange={setClearS3Secret}
                  />
                )}

                <Input
                  label="Public Base URL (Optional CDN / Public Bucket)"
                  value={s3PublicBaseUrl}
                  onChange={(e) => setS3PublicBaseUrl(e.target.value)}
                  placeholder="https://cdn.example.com (leave empty to generate presigned URLs)"
                />

                <div className="grid grid-cols-3 gap-3">
                  <Input
                    label="Object Key Prefix"
                    value={s3Prefix}
                    onChange={(e) => setS3Prefix(e.target.value)}
                    placeholder="images/"
                  />
                  <Input
                    label="Presign Expiry (h)"
                    type="number"
                    min={1}
                    value={s3PresignExpiryHours}
                    onChange={(e) => setS3PresignExpiryHours(parseInt(e.target.value, 10) || 24)}
                  />
                  <Input
                    label="Max Image (MB)"
                    type="number"
                    min={1}
                    value={s3MaxImageMB}
                    onChange={(e) => setS3MaxImageMB(parseInt(e.target.value, 10) || 32)}
                  />
                </div>

                <Checkbox
                  label="Force Path-Style Addressing (Required for MinIO / Path-Style Buckets)"
                  checked={s3ForcePathStyle}
                  onChange={setS3ForcePathStyle}
                />

                {s3Error && <p className="text-xs text-red-500">{s3Error}</p>}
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
          ) : activeTab === 's3' ? (
            <>
              <Button type="button" variant="outline" onClick={handleTestS3} disabled={testingS3 || savingS3}>
                {testingS3 ? 'Testing...' : 'Test Connection'}
              </Button>
              <Button type="submit" form="settings-s3-form" disabled={savingS3 || testingS3}>
                {savingS3 ? 'Saving...' : 'Save S3'}
              </Button>
            </>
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
