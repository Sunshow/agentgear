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
import {
  useGatewayStore,
  GatewayConfig,
  AudioGatewayConfig,
  AudioBillingConfig,
  TTSGatewayConfig,
  TTSBillingConfig,
  ASRGatewayConfig,
  ASRBillingConfig,
} from '../../store/gateway-store'
import { useConnectionStore } from '../../store/connection-store'

interface GatewayFormProps {
  open: boolean
  onClose: () => void
  gateway?: GatewayConfig | null
}

const DEFAULT_AUDIO_BILLING_MODELS = {
  text: 'seed-audio-text',
  reference: 'seed-audio-reference',
  video_reference: 'seed-audio-video-ref',
  dubbing: 'seed-audio-dubbing',
  separation: 'seed-audio-separation',
}

const DEFAULT_TTS_BILLING_MODEL = 'seed-tts-3'
const DEFAULT_ASR_BILLING_MODEL = 'seed-asr-2'

interface AudioModelRow {
  from: string
  to: string
}

interface SecretInputProps {
  label: string
  value: string
  onChange: (value: string) => void
  placeholder?: string
  hint?: string
  required?: boolean
}

function SecretInput({ label, value, onChange, placeholder, hint, required }: SecretInputProps) {
  const [visible, setVisible] = useState(false)
  return (
    <div className="space-y-1.5">
      <label className="text-sm font-medium">{label}</label>
      <div className="relative flex items-center">
        <input
          type={visible ? 'text' : 'password'}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder={placeholder}
          required={required}
          autoComplete="off"
          className="flex h-9 w-full rounded-md border border-input bg-[var(--background)] px-3 py-1 pr-9 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
        />
        <button
          type="button"
          onClick={() => setVisible((v) => !v)}
          className="absolute right-2 rounded p-1 text-muted-foreground hover:text-foreground"
          aria-label={visible ? 'Hide secret' : 'Show secret'}
        >
          {visible ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
        </button>
      </div>
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  )
}

function parseOptionalPositiveInt(value: string): number | undefined {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  const parsed = parseInt(trimmed, 10)
  return Number.isFinite(parsed) && parsed > 0 ? parsed : undefined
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
  const [localError, setLocalError] = useState('')
  const [audioModelRows, setAudioModelRows] = useState<AudioModelRow[]>([])

  useEffect(() => {
    setShowKey(false)
    setLocalError('')
    setAudioModelRows(
      gateway?.audio?.models
        ? Object.entries(gateway.audio.models).map(([from, to]) => ({ from, to }))
        : []
    )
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

  const isSeedAudio = (form.protocol || '').trim().toLowerCase() === 'seedaudio'
  const isSeedTTS = (form.protocol || '').trim().toLowerCase() === 'seedtts'
  const isSeedASR = (form.protocol || '').trim().toLowerCase() === 'seedasr'
  const audio = form.audio || {}
  const billing = audio.billing || {}
  const tts = form.tts || {}
  const ttsBilling = tts.billing || {}
  const asr = form.asr || {}
  const asrBilling = asr.billing || {}

  const updateAudio = (patch: Partial<AudioGatewayConfig>) => {
    setForm((prev) => ({ ...prev, audio: { ...(prev.audio || {}), ...patch } }))
  }

  const updateBilling = (patch: Partial<AudioBillingConfig>) => {
    setForm((prev) => {
      const prevAudio = prev.audio || {}
      const prevBilling = prevAudio.billing || {}
      return {
        ...prev,
        audio: { ...prevAudio, billing: { ...prevBilling, ...patch } },
      }
    })
  }

  const toggleBilling = (checked: boolean) => {
    setForm((prev) => {
      const prevAudio = prev.audio || {}
      const prevBilling = prevAudio.billing || {}
      const hasAliases = Boolean(
        prevBilling.models &&
          Object.values(prevBilling.models).some((value) => (value || '').trim() !== '')
      )
      return {
        ...prev,
        audio: {
          ...prevAudio,
          billing: {
            ...prevBilling,
            enabled: checked,
            models:
              hasAliases || !checked
                ? prevBilling.models
                : { ...DEFAULT_AUDIO_BILLING_MODELS },
          },
        },
      }
    })
  }

  const updateTTS = (patch: Partial<TTSGatewayConfig>) => {
    setForm((prev) => ({ ...prev, tts: { ...(prev.tts || {}), ...patch } }))
  }

  const updateTTSBilling = (patch: Partial<TTSBillingConfig>) => {
    setForm((prev) => {
      const prevTTS = prev.tts || {}
      const prevBilling = prevTTS.billing || {}
      return {
        ...prev,
        tts: { ...prevTTS, billing: { ...prevBilling, ...patch } },
      }
    })
  }

  const toggleTTSBilling = (checked: boolean) => {
    setForm((prev) => {
      const prevTTS = prev.tts || {}
      const prevBilling = prevTTS.billing || {}
      return {
        ...prev,
        tts: {
          ...prevTTS,
          billing: {
            ...prevBilling,
            enabled: checked,
            model: prevBilling.model?.trim() || (checked ? DEFAULT_TTS_BILLING_MODEL : ''),
          },
        },
      }
    })
  }

  const updateASR = (patch: Partial<ASRGatewayConfig>) => {
    setForm((prev) => ({ ...prev, asr: { ...(prev.asr || {}), ...patch } }))
  }

  const updateASRBilling = (patch: Partial<ASRBillingConfig>) => {
    setForm((prev) => {
      const prevASR = prev.asr || {}
      const prevBilling = prevASR.billing || {}
      return {
        ...prev,
        asr: { ...prevASR, billing: { ...prevBilling, ...patch } },
      }
    })
  }

  const toggleASRBilling = (checked: boolean) => {
    setForm((prev) => {
      const prevASR = prev.asr || {}
      const prevBilling = prevASR.billing || {}
      return {
        ...prev,
        asr: {
          ...prevASR,
          billing: {
            ...prevBilling,
            enabled: checked,
            model: prevBilling.model?.trim() || (checked ? DEFAULT_ASR_BILLING_MODEL : ''),
          },
        },
      }
    })
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoading(true)
    setLocalError('')

    const payload: GatewayConfig = {
      ...form,
      name: form.name.trim(),
      path: form.path.trim(),
      upstream: form.upstream.trim(),
      protocol: form.protocol?.trim().toLowerCase() || undefined,
      api_key: form.api_key?.trim() || undefined,
    }

    if (isSeedAudio) {
      const nextAudio: AudioGatewayConfig = { ...(form.audio || {}) }
      const mapping: Record<string, string> = {}
      for (const row of audioModelRows) {
        const from = row.from.trim()
        const to = row.to.trim()
        if (!from && !to) continue
        if (!from || !to) {
          setLocalError('Each model mapping row needs both a client model and an Ark model / endpoint')
          setLoading(false)
          return
        }
        mapping[from] = to
      }
      if (Object.keys(mapping).length > 0) {
        nextAudio.models = mapping
      } else {
        delete nextAudio.models
      }
      if (nextAudio.api_key?.trim()) {
        nextAudio.api_key = nextAudio.api_key.trim()
      } else {
        delete nextAudio.api_key
      }

      if (nextAudio.billing) {
        const current = nextAudio.billing
        const nextBilling: AudioBillingConfig = { enabled: Boolean(current.enabled) }
        const sub2apiUrl = current.sub2api_url?.trim()
        if (sub2apiUrl) nextBilling.sub2api_url = sub2apiUrl
        const fixedKey = current.api_key?.trim()
        if (fixedKey) nextBilling.api_key = fixedKey
        const stubKey = current.stub_api_key?.trim()
        if (stubKey) nextBilling.stub_api_key = stubKey
        if (current.request_timeout_seconds) {
          nextBilling.request_timeout_seconds = current.request_timeout_seconds
        }
        if (current.retry_interval_seconds) {
          nextBilling.retry_interval_seconds = current.retry_interval_seconds
        }
        const cleanModels = {
          text: current.models?.text?.trim() || '',
          reference: current.models?.reference?.trim() || '',
          video_reference: current.models?.video_reference?.trim() || '',
          dubbing: current.models?.dubbing?.trim() || '',
          separation: current.models?.separation?.trim() || '',
        }
        if (Object.values(cleanModels).some((value) => value !== '')) {
          nextBilling.models = cleanModels
        }
        if (nextBilling.enabled) {
          if (!nextBilling.sub2api_url) {
            setLocalError('SeedAudio billing requires the sub2api URL')
            setLoading(false)
            return
          }
          const missing = Object.entries(cleanModels)
            .filter(([, value]) => !value)
            .map(([key]) => key)
          if (missing.length > 0) {
            setLocalError(`SeedAudio billing requires all five model aliases (missing: ${missing.join(', ')})`)
            setLoading(false)
            return
          }
          if (!nextAudio.api_key && !nextBilling.api_key) {
            setLocalError('Billing with caller credentials requires an Ark API key on this gateway')
            setLoading(false)
            return
          }
        }
        nextAudio.billing = nextBilling
      }
      payload.audio = nextAudio
    }

    if (isSeedTTS) {
      const nextTTS: TTSGatewayConfig = { ...(form.tts || {}) }
      if (nextTTS.api_key?.trim()) {
        nextTTS.api_key = nextTTS.api_key.trim()
      } else {
        delete nextTTS.api_key
      }
      if (!nextTTS.api_key) {
        setLocalError('SeedTTS requires the Doubao Speech API Key (tts.api_key)')
        setLoading(false)
        return
      }
      if (nextTTS.billing) {
        const current = nextTTS.billing
        const nextBilling: TTSBillingConfig = { enabled: Boolean(current.enabled) }
        const sub2apiUrl = current.sub2api_url?.trim()
        if (sub2apiUrl) nextBilling.sub2api_url = sub2apiUrl
        const fixedKey = current.api_key?.trim()
        if (fixedKey) nextBilling.api_key = fixedKey
        const stubKey = current.stub_api_key?.trim()
        if (stubKey) nextBilling.stub_api_key = stubKey
        const model = current.model?.trim()
        if (model) nextBilling.model = model
        if (current.request_timeout_seconds) {
          nextBilling.request_timeout_seconds = current.request_timeout_seconds
        }
        if (current.retry_interval_seconds) {
          nextBilling.retry_interval_seconds = current.retry_interval_seconds
        }
        if (nextBilling.enabled) {
          if (!nextBilling.sub2api_url) {
            setLocalError('SeedTTS billing requires the sub2api URL')
            setLoading(false)
            return
          }
          if (!nextBilling.model) {
            setLocalError('SeedTTS billing requires a billing model alias')
            setLoading(false)
            return
          }
        }
        nextTTS.billing = nextBilling
      }
      payload.tts = nextTTS
    }

    if (isSeedASR) {
      const nextASR: ASRGatewayConfig = { ...(form.asr || {}) }
      if (nextASR.api_key?.trim()) {
        nextASR.api_key = nextASR.api_key.trim()
      } else {
        delete nextASR.api_key
      }
      if (!nextASR.api_key) {
        setLocalError('SeedASR requires the speech API Key (asr.api_key)')
        setLoading(false)
        return
      }
      if (nextASR.resource_id?.trim()) {
        nextASR.resource_id = nextASR.resource_id.trim()
      } else {
        delete nextASR.resource_id
      }
      if (nextASR.billing) {
        const current = nextASR.billing
        const nextBilling: ASRBillingConfig = { enabled: Boolean(current.enabled) }
        const sub2apiUrl = current.sub2api_url?.trim()
        if (sub2apiUrl) nextBilling.sub2api_url = sub2apiUrl
        const fixedKey = current.api_key?.trim()
        if (fixedKey) nextBilling.api_key = fixedKey
        const stubKey = current.stub_api_key?.trim()
        if (stubKey) nextBilling.stub_api_key = stubKey
        const model = current.model?.trim()
        if (model) nextBilling.model = model
        if (current.request_timeout_seconds) {
          nextBilling.request_timeout_seconds = current.request_timeout_seconds
        }
        if (current.retry_interval_seconds) {
          nextBilling.retry_interval_seconds = current.retry_interval_seconds
        }
        if (nextBilling.enabled) {
          if (!nextBilling.sub2api_url) {
            setLocalError('SeedASR billing requires the sub2api URL')
            setLoading(false)
            return
          }
          if (!nextBilling.model) {
            setLocalError('SeedASR billing requires a billing model alias')
            setLoading(false)
            return
          }
        }
        nextASR.billing = nextBilling
      }
      payload.asr = nextASR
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
                placeholder="doubao / seedaudio / seedtts / seedasr (optional)"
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

            {isSeedAudio && (
              <div className="space-y-4 rounded-md border border-blue-500/30 bg-blue-500/5 p-3">
                <div>
                  <h3 className="text-sm font-semibold">SeedAudio Adapter</h3>
                  <p className="mt-1 text-xs text-muted-foreground">
                    Forwards Ark /api/v3/contents/generations from &lt;mount&gt;/api/v3/contents/generations.
                    Billing stub is mounted at &lt;mount&gt;/stub/api/v3/contents/generations/tasks.
                  </p>
                </div>

                <SecretInput
                  label="Ark API Key (audio.api_key)"
                  value={audio.api_key || ''}
                  onChange={(value) => updateAudio({ api_key: value })}
                  placeholder="Forward client Authorization if empty"
                  hint="Required when billing uses the caller's sub2api API key."
                />

                <div className="space-y-2">
                  <div className="flex items-center justify-between">
                    <span className="text-sm font-medium">Model Mapping (optional)</span>
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => setAudioModelRows((rows) => [...rows, { from: '', to: '' }])}
                    >
                      Add mapping
                    </Button>
                  </div>
                  {audioModelRows.length === 0 && (
                    <p className="text-xs text-muted-foreground">
                      Forward the request model unchanged when empty.
                    </p>
                  )}
                  {audioModelRows.map((row, index) => (
                    <div key={index} className="grid grid-cols-[1fr_1fr_auto] items-end gap-2">
                      <Input
                        label="Client model"
                        value={row.from}
                        onChange={(e) =>
                          setAudioModelRows((rows) =>
                            rows.map((item, i) =>
                              i === index ? { ...item, from: e.target.value } : item
                            )
                          )
                        }
                        placeholder="doubao-seed-audio-1-5-261128"
                      />
                      <Input
                        label="Ark model / endpoint"
                        value={row.to}
                        onChange={(e) =>
                          setAudioModelRows((rows) =>
                            rows.map((item, i) =>
                              i === index ? { ...item, to: e.target.value } : item
                            )
                          )
                        }
                        placeholder="ep-..."
                      />
                      <Button
                        type="button"
                        variant="outline"
                        onClick={() =>
                          setAudioModelRows((rows) => rows.filter((_, i) => i !== index))
                        }
                      >
                        Remove
                      </Button>
                    </div>
                  ))}
                </div>

                <div className="space-y-3 border-t border-blue-500/20 pt-3">
                  <Checkbox
                    label="Enable sub2api billing (Seedance stub)"
                    checked={Boolean(billing.enabled)}
                    onChange={toggleBilling}
                  />
                  {billing.enabled && (
                    <div className="space-y-3">
                      <Input
                        label="sub2api URL"
                        value={billing.sub2api_url || ''}
                        onChange={(e) => updateBilling({ sub2api_url: e.target.value })}
                        placeholder="http://127.0.0.1:8080"
                        required
                      />
                      <SecretInput
                        label="Fixed sub2api API Key (optional)"
                        value={billing.api_key || ''}
                        onChange={(value) => updateBilling({ api_key: value })}
                        placeholder="Empty: bill the caller's sub2api API key"
                        hint="When empty, each request uses its Authorization bearer as the sub2api API key and is preflighted against /v1/usage."
                      />
                      <SecretInput
                        label="Stub API Key"
                        value={billing.stub_api_key || ''}
                        onChange={(value) => updateBilling({ stub_api_key: value })}
                        placeholder="Must match the Seedance account api_key in sub2api"
                        hint="Set the same value on the dedicated OpenAI API-key Seedance account in sub2api (base URL <this gateway URL>/stub)."
                      />
                      <div className="grid grid-cols-2 gap-3">
                        <Input
                          label="Text / no-video alias"
                          value={billing.models?.text || ''}
                          onChange={(e) =>
                            updateBilling({ models: { ...billing.models, text: e.target.value } })
                          }
                          placeholder="seed-audio-text"
                          required
                        />
                        <Input
                          label="Reference (no video) alias"
                          value={billing.models?.reference || ''}
                          onChange={(e) =>
                            updateBilling({
                              models: { ...billing.models, reference: e.target.value },
                            })
                          }
                          placeholder="seed-audio-reference"
                          required
                        />
                        <Input
                          label="Video reference alias"
                          value={billing.models?.video_reference || ''}
                          onChange={(e) =>
                            updateBilling({
                              models: { ...billing.models, video_reference: e.target.value },
                            })
                          }
                          placeholder="seed-audio-video-ref"
                          required
                        />
                        <Input
                          label="Dubbing alias"
                          value={billing.models?.dubbing || ''}
                          onChange={(e) =>
                            updateBilling({ models: { ...billing.models, dubbing: e.target.value } })
                          }
                          placeholder="seed-audio-dubbing"
                          required
                        />
                        <Input
                          label="Separation alias"
                          value={billing.models?.separation || ''}
                          onChange={(e) =>
                            updateBilling({
                              models: { ...billing.models, separation: e.target.value },
                            })
                          }
                          placeholder="seed-audio-separation"
                          required
                        />
                      </div>
                      <div className="grid grid-cols-2 gap-3">
                        <Input
                          label="Billing request timeout (s)"
                          type="number"
                          min={1}
                          value={billing.request_timeout_seconds ?? ''}
                          onChange={(e) =>
                            updateBilling({
                              request_timeout_seconds: parseOptionalPositiveInt(e.target.value),
                            })
                          }
                          placeholder="10"
                        />
                        <Input
                          label="Billing retry interval (s)"
                          type="number"
                          min={1}
                          value={billing.retry_interval_seconds ?? ''}
                          onChange={(e) =>
                            updateBilling({
                              retry_interval_seconds: parseOptionalPositiveInt(e.target.value),
                            })
                          }
                          placeholder="30"
                        />
                      </div>
                      <p className="text-xs text-muted-foreground">
                        Configure each alias price in sub2api group per-model pricing: billing mode Token,
                        input 0, output $/MTok = CNY/min ÷ FX × 16.6667. The stub returns
                        completion_tokens = usage.duration_ms rounded up to whole seconds.
                      </p>
                    </div>
                  )}
                </div>
              </div>
            )}

            {isSeedTTS && (
              <div className="space-y-4 rounded-md border border-blue-500/30 bg-blue-500/5 p-3">
                <div>
                  <h3 className="text-sm font-semibold">SeedTTS Adapter</h3>
                  <p className="mt-1 text-xs text-muted-foreground">
                    Forwards Doubao Speech streaming TTS from &lt;mount&gt;/api/v3/text-to-speech/&#123;voice_id&#125;/streaming
                    to &lt;upstream&gt;/api/v3/text-to-speech/&#123;voice_id&#125;/streaming with X-Api-Key.
                    Billing stub is mounted at &lt;mount&gt;/stub/api/v3/contents/generations/tasks.
                  </p>
                </div>

                <SecretInput
                  label="Doubao Speech API Key (tts.api_key)"
                  value={tts.api_key || ''}
                  onChange={(value) => updateTTS({ api_key: value })}
                  placeholder="Speech console API Key (sent upstream as X-Api-Key)"
                  hint="Required. This is the Doubao Speech console API Key, not the Ark key."
                  required
                />

                <div className="space-y-3 border-t border-blue-500/20 pt-3">
                  <Checkbox
                    label="Enable sub2api billing (Seedance stub)"
                    checked={Boolean(ttsBilling.enabled)}
                    onChange={toggleTTSBilling}
                  />
                  {ttsBilling.enabled && (
                    <div className="space-y-3">
                      <Input
                        label="sub2api URL"
                        value={ttsBilling.sub2api_url || ''}
                        onChange={(e) => updateTTSBilling({ sub2api_url: e.target.value })}
                        placeholder="http://sub2api:8080"
                        required
                      />
                      <SecretInput
                        label="Fixed sub2api API Key (optional)"
                        value={ttsBilling.api_key || ''}
                        onChange={(value) => updateTTSBilling({ api_key: value })}
                        placeholder="Leave empty to bill the caller's key"
                        hint="Leave empty to charge the caller's sub2api key (validated via /v1/usage)."
                      />
                      <SecretInput
                        label="Stub API Key (optional)"
                        value={ttsBilling.stub_api_key || ''}
                        onChange={(value) => updateTTSBilling({ stub_api_key: value })}
                        placeholder="Matches sub2api Seedance account API Key"
                        hint="Required only if a sub2api Seedance account points at this gateway's stub; if it reuses the SeedAudio stub, leave empty."
                      />
                      <Input
                        label="Billing model alias"
                        value={ttsBilling.model || ''}
                        onChange={(e) => updateTTSBilling({ model: e.target.value })}
                        placeholder="seed-tts-3"
                        required
                      />
                      <div className="grid grid-cols-2 gap-3">
                        <Input
                          label="Billing request timeout (s)"
                          type="number"
                          min={1}
                          value={ttsBilling.request_timeout_seconds ?? ''}
                          onChange={(e) =>
                            updateTTSBilling({
                              request_timeout_seconds: parseOptionalPositiveInt(e.target.value),
                            })
                          }
                          placeholder="10"
                        />
                        <Input
                          label="Billing retry interval (s)"
                          type="number"
                          min={1}
                          value={ttsBilling.retry_interval_seconds ?? ''}
                          onChange={(e) =>
                            updateTTSBilling({
                              retry_interval_seconds: parseOptionalPositiveInt(e.target.value),
                            })
                          }
                          placeholder="30"
                        />
                      </div>
                      <p className="text-xs text-muted-foreground">
                        SeedTTS bills input text, not duration: the stub returns completion_tokens =
                        billable characters (Han=2, other characters=1; SSML tags count). Configure the
                        alias with Token billing, input 0, output $/MTok = CNY per 10,000 chars ÷ FX × 100.
                        ¥1.5/万字符 at 1元=1美元 = 150 $/MTok before the group multiplier.
                      </p>
                    </div>
                  )}
                </div>
              </div>
            )}

            {isSeedASR && (
              <div className="space-y-4 rounded-md border border-blue-500/30 bg-blue-500/5 p-3">
                <div>
                  <h3 className="text-sm font-semibold">SeedASR Adapter (OpenAI chat completions)</h3>
                  <p className="mt-1 text-xs text-muted-foreground">
                    Exposes &lt;mount&gt;/v1/chat/completions and converts an audio input_audio or
                    audio_url message to Doubao Speech one-sentence ASR 2.0 WebSocket. Billing stub is
                    mounted at &lt;mount&gt;/stub/api/v3/contents/generations/tasks.
                  </p>
                </div>

                <SecretInput
                  label="Speech API Key (asr.api_key)"
                  value={asr.api_key || ''}
                  onChange={(value) => updateASR({ api_key: value })}
                  placeholder="Ark Agent Plan API Key (ark-...) or Speech console Key"
                  hint="Required. Use an Ark Agent Plan API Key (ark-...) for the /api/v3/plan/ upstream, or a Doubao Speech console API Key for the standard upstream."
                  required
                />

                <div className="space-y-1.5">
                  <Input
                    label="Resource ID (asr.resource_id)"
                    value={asr.resource_id || ''}
                    onChange={(e) => updateASR({ resource_id: e.target.value })}
                    placeholder="volc.seedasr.sauc.duration"
                  />
                  <p className="text-xs text-muted-foreground">
                    Defaults to the 2.0 hourly plan volc.seedasr.sauc.duration. Use
                    volc.seedasr.sauc.concurrent for the concurrency plan.
                  </p>
                </div>

                <div className="space-y-3 border-t border-blue-500/20 pt-3">
                  <Checkbox
                    label="Enable sub2api billing (Seedance stub)"
                    checked={Boolean(asrBilling.enabled)}
                    onChange={toggleASRBilling}
                  />
                  {asrBilling.enabled && (
                    <div className="space-y-3">
                      <Input
                        label="sub2api URL"
                        value={asrBilling.sub2api_url || ''}
                        onChange={(e) => updateASRBilling({ sub2api_url: e.target.value })}
                        placeholder="http://sub2api:8080"
                        required
                      />
                      <SecretInput
                        label="Fixed sub2api API Key (optional)"
                        value={asrBilling.api_key || ''}
                        onChange={(value) => updateASRBilling({ api_key: value })}
                        placeholder="Leave empty to bill the caller's key"
                        hint="Leave empty to charge the caller's sub2api key (validated via /v1/usage)."
                      />
                      <SecretInput
                        label="Stub API Key (optional)"
                        value={asrBilling.stub_api_key || ''}
                        onChange={(value) => updateASRBilling({ stub_api_key: value })}
                        placeholder="Matches sub2api Seedance account API Key"
                        hint="Needed only if a sub2api Seedance account points at this gateway's own stub; reusing the SeedAudio stub needs no second account."
                      />
                      <Input
                        label="Billing model alias"
                        value={asrBilling.model || ''}
                        onChange={(e) => updateASRBilling({ model: e.target.value })}
                        placeholder="seed-asr-2"
                        required
                      />
                      <div className="grid grid-cols-2 gap-3">
                        <Input
                          label="Billing request timeout (s)"
                          type="number"
                          min={1}
                          value={asrBilling.request_timeout_seconds ?? ''}
                          onChange={(e) =>
                            updateASRBilling({
                              request_timeout_seconds: parseOptionalPositiveInt(e.target.value),
                            })
                          }
                          placeholder="10"
                        />
                        <Input
                          label="Billing retry interval (s)"
                          type="number"
                          min={1}
                          value={asrBilling.retry_interval_seconds ?? ''}
                          onChange={(e) =>
                            updateASRBilling({
                              retry_interval_seconds: parseOptionalPositiveInt(e.target.value),
                            })
                          }
                          placeholder="30"
                        />
                      </div>
                      <p className="text-xs text-muted-foreground">
                        SeedASR bills audio duration: the stub returns completion_tokens = duration_ms.
                        Configure the alias with Token billing, input 0, output $/MTok = CNY per hour ÷ FX
                        ÷ 3.6. ¥1/小时 at 1元=1美元 = 0.2777778 $/MTok before the group multiplier.
                      </p>
                    </div>
                  )}
                </div>
              </div>
            )}

            <Checkbox
              label="Enabled"
              checked={form.enabled}
              onChange={(checked) => setForm({ ...form, enabled: checked })}
            />

            {(localError || error) && (
              <p className="text-sm text-red-500">{localError || error}</p>
            )}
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
