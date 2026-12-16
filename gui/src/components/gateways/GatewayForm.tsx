import { useState, useEffect } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import {
  ResizableDialog,
  ResizableDialogContent,
  ResizableDialogHeader,
  ResizableDialogBody,
  ResizableDialogFooter,
  ResizableDialogTitle,
} from '../ui/resizable-dialog'
import { Input, Checkbox, Button, Select } from '../ui/dialog'
import { useGatewayStore, GatewayConfig } from '../../store/gateway-store'
import { useConnectionStore } from '../../store/connection-store'

interface GatewayFormProps {
  open: boolean
  onClose: () => void
  gateway?: GatewayConfig | null
}

const DEFAULT_FORM: GatewayConfig = {
  name: '',
  path: '',
  upstream: '',
  type: '',
  passthrough: true,
  default_action: 'fallback',
  api_key: '',
  auth_header: 'auto',
  default_block_status: 403,
  default_block_message: 'Client User-Agent is not allowed',
  timeout: 300,
  enabled: true,
}

export function GatewayForm({ open, onClose, gateway }: GatewayFormProps) {
  const { apiUrl } = useConnectionStore()
  const { createGateway, updateGateway, error } = useGatewayStore()
  const [loading, setLoading] = useState(false)
  const [showKey, setShowKey] = useState(false)
  const [form, setForm] = useState<GatewayConfig>(DEFAULT_FORM)

  useEffect(() => {
    setShowKey(false)
    if (gateway) {
      setForm({
        ...DEFAULT_FORM,
        ...gateway,
        passthrough: Boolean(gateway.passthrough),
        default_action: gateway.default_action || 'fallback',
        auth_header: gateway.auth_header || 'auto',
        default_block_status: gateway.default_block_status || 403,
        default_block_message: gateway.default_block_message || 'Client User-Agent is not allowed',
      })
    } else {
      setForm(DEFAULT_FORM)
    }
  }, [gateway, open])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoading(true)

    const payload: GatewayConfig = {
      ...form,
      name: form.name.trim(),
      path: form.path.trim(),
      upstream: form.upstream.trim(),
      api_key: form.api_key?.trim() || undefined,
    }

    const success = gateway
      ? await updateGateway(apiUrl, gateway.name, payload)
      : await createGateway(apiUrl, payload)

    setLoading(false)
    if (success) {
      onClose()
    }
  }

  const isEdit = !!gateway
  const isDefaultBlock = form.default_action === 'block'

  return (
    <ResizableDialog open={open} onOpenChange={(o) => !o && onClose()}>
      <ResizableDialogContent
        defaultWidth={520}
        defaultHeight={620}
        minWidth={400}
        minHeight={480}
      >
        <ResizableDialogHeader>
          <ResizableDialogTitle>{isEdit ? 'Edit Gateway' : 'Add Gateway'}</ResizableDialogTitle>
        </ResizableDialogHeader>
        <ResizableDialogBody>
          <form id="gateway-form" onSubmit={handleSubmit} className="space-y-4">
            <div className="grid grid-cols-2 gap-3">
              <Input
                label="Name"
                value={form.name}
                onChange={(e) => setForm({ ...form, name: e.target.value })}
                placeholder="e.g., sub2api-router"
                required
                disabled={isEdit}
              />

              <Input
                label="Mount Path"
                value={form.path}
                onChange={(e) => setForm({ ...form, path: e.target.value })}
                placeholder="e.g., /router"
                required
              />
            </div>

            <div className="rounded-md border bg-muted/20 p-3 space-y-2">
              <Checkbox
                label="Raw Passthrough Mode (Recommended for sub2api / Multi-Protocol Router)"
                checked={Boolean(form.passthrough)}
                onChange={(checked) => setForm({ ...form, passthrough: checked })}
              />
              <p className="text-xs text-muted-foreground">
                Forwards request bodies and SSE streams byte-for-byte without Anthropic-specific body or
                SSE rewriting. Compatible with OpenAI Responses, Chat Completions, Anthropic Messages, and Gemini.
              </p>
            </div>

            <Select
              label="Unmatched Request Policy (When No Routing Rule Matches)"
              value={form.default_action || 'fallback'}
              onChange={(e) =>
                setForm({ ...form, default_action: e.target.value as 'fallback' | 'block' })
              }
            >
              <option value="fallback">Fallback to Default Upstream URL</option>
              <option value="block">Block Request (Strict UA / Tag Whitelist Mode)</option>
            </Select>

            <Input
              label={
                isDefaultBlock
                  ? 'Base Upstream URL (Optional - inherited when a Route Target leaves Upstream empty)'
                  : 'Default Upstream URL'
              }
              value={form.upstream}
              onChange={(e) => setForm({ ...form, upstream: e.target.value })}
              placeholder="e.g., http://127.0.0.1:8080 or https://api.openai.com"
              required={!isDefaultBlock}
            />

            {!isDefaultBlock ? (
              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1.5">
                  <label className="text-sm font-medium">Default API Key (Optional)</label>
                  <div className="relative flex items-center">
                    <input
                      type={showKey ? 'text' : 'password'}
                      value={form.api_key || ''}
                      onChange={(e) => setForm({ ...form, api_key: e.target.value })}
                      placeholder="Forward incoming auth if empty"
                      className="flex h-9 w-full rounded-md border border-input bg-[var(--background)] px-3 py-1 pr-9 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                    />
                    <button
                      type="button"
                      onClick={() => setShowKey((v) => !v)}
                      className="absolute right-2 rounded p-1 text-muted-foreground hover:text-foreground"
                    >
                      {showKey ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                    </button>
                  </div>
                </div>
                <Select
                  label="Default Auth Header"
                  value={form.auth_header || 'auto'}
                  onChange={(e) =>
                    setForm({
                      ...form,
                      auth_header: e.target.value as 'auto' | 'authorization' | 'x-api-key' | 'both',
                    })
                  }
                >
                  <option value="auto">Auto</option>
                  <option value="authorization">Authorization: Bearer</option>
                  <option value="x-api-key">X-Api-Key</option>
                  <option value="both">Both</option>
                </Select>
              </div>
            ) : (
              <div className="grid grid-cols-3 gap-3 rounded-md border border-red-500/30 bg-red-500/5 p-3">
                <Input
                  label="Block Status"
                  type="number"
                  min={400}
                  max={599}
                  value={form.default_block_status || 403}
                  onChange={(e) =>
                    setForm({ ...form, default_block_status: parseInt(e.target.value, 10) || 403 })
                  }
                />
                <div className="col-span-2">
                  <Input
                    label="Block Message"
                    value={form.default_block_message || ''}
                    onChange={(e) => setForm({ ...form, default_block_message: e.target.value })}
                    placeholder="Client User-Agent is not allowed"
                  />
                </div>
              </div>
            )}

            <div className="grid grid-cols-3 gap-3">
              <Input
                label="Upstream Type Tag"
                value={form.type}
                onChange={(e) => setForm({ ...form, type: e.target.value })}
                placeholder="warp / kiro (optional)"
              />
              <Input
                label="Protocol Adapter"
                value={form.protocol || ''}
                onChange={(e) => setForm({ ...form, protocol: e.target.value })}
                placeholder="doubao (optional)"
              />
              <Input
                label="Timeout (s)"
                type="number"
                value={form.timeout}
                onChange={(e) => setForm({ ...form, timeout: parseInt(e.target.value, 10) || 300 })}
                min={1}
                required
              />
            </div>

            <Checkbox
              label="Enabled"
              checked={form.enabled}
              onChange={(checked) => setForm({ ...form, enabled: checked })}
            />

            {error && <p className="text-sm text-red-500">{error}</p>}
          </form>
        </ResizableDialogBody>
        <ResizableDialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="gateway-form" disabled={loading}>
            {loading ? 'Saving...' : isEdit ? 'Update' : 'Create'}
          </Button>
        </ResizableDialogFooter>
      </ResizableDialogContent>
    </ResizableDialog>
  )
}
