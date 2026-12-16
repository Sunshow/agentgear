import { useState, useEffect } from 'react'
import {
  ResizableDialog,
  ResizableDialogContent,
  ResizableDialogHeader,
  ResizableDialogBody,
  ResizableDialogFooter,
  ResizableDialogTitle,
} from '../ui/resizable-dialog'
import { Input, Button, Select } from '../ui/dialog'
import { TagGroup } from '../ui/tag-group'
import { useRoutingStore } from '../../store/routing-store'
import { useGatewayStore } from '../../store/gateway-store'
import { useConnectionStore } from '../../store/connection-store'
import { cn } from '../../lib/utils'

interface RouteTestDialogProps {
  open: boolean
  onClose: () => void
}

const UA_PRESETS = [
  { label: 'Claude Code CLI', ua: 'claude-cli/2.1.348 (external, cli)' },
  { label: 'Codex CLI', ua: 'codex_cli_rs/0.177.3 (Ubuntu 22.4.0; x86_64) xterm-256color' },
  { label: 'WorkBuddy', ua: 'WorkBuddy/5.9.3 WorkBuddy/5.9.3 CLI/2.165.0' },
  { label: 'google-genai-sdk', ua: 'google-genai-sdk/1.82.0 gl-go/go1.28-20261211-RC00' },
  { label: 'OpenCode', ua: 'opencode/1.2.6' },
  { label: 'Factory Droid', ua: 'factory-cli/1.0.0' },
]

export function RouteTestDialog({ open, onClose }: RouteTestDialogProps) {
  const { apiUrl } = useConnectionStore()
  const { gateways, fetchGateways } = useGatewayStore()
  const { simulateRouting, testing, testResult, clearTestResult, error } = useRoutingStore()

  const [gateway, setGateway] = useState('')
  const [path, setPath] = useState('/v1/messages')
  const [userAgent, setUserAgent] = useState(UA_PRESETS[0].ua)
  const [extraHeaderKey, setExtraHeaderKey] = useState('')
  const [extraHeaderVal, setExtraHeaderVal] = useState('')

  useEffect(() => {
    if (open) {
      clearTestResult()
      fetchGateways(apiUrl)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, apiUrl])

  useEffect(() => {
    if (!gateway && gateways.length > 0) {
      setGateway(gateways[0].name)
      setPath(`${gateways[0].path}/v1/messages`)
    }
  }, [gateways, gateway])

  const handleGatewayChange = (gwName: string) => {
    setGateway(gwName)
    const found = gateways.find((g) => g.name === gwName)
    if (found) {
      setPath(`${found.path}/v1/messages`)
    }
  }

  const handleSimulate = async (e: React.FormEvent) => {
    e.preventDefault()
    const headers: Record<string, string> = {}
    if (userAgent.trim()) {
      headers['User-Agent'] = userAgent.trim()
    }
    if (extraHeaderKey.trim()) {
      headers[extraHeaderKey.trim()] = extraHeaderVal
    }
    await simulateRouting(apiUrl, {
      gateway,
      method: 'POST',
      path,
      headers,
    })
  }

  const isBlocked =
    testResult?.routing.action === 'block' || testResult?.routing.action === 'default_block'

  return (
    <ResizableDialog open={open} onOpenChange={(o) => !o && onClose()}>
      <ResizableDialogContent defaultWidth={560} defaultHeight={600} minWidth={450} minHeight={480}>
        <ResizableDialogHeader>
          <ResizableDialogTitle>Simulate User-Agent &amp; Tag Routing</ResizableDialogTitle>
        </ResizableDialogHeader>
        <ResizableDialogBody>
          <form id="route-test-form" onSubmit={handleSimulate} className="space-y-4">
            <div className="grid grid-cols-2 gap-3">
              <Select
                label="Target Gateway"
                value={gateway}
                onChange={(e) => handleGatewayChange(e.target.value)}
              >
                <option value="">(No specific gateway)</option>
                {gateways.map((g) => (
                  <option key={g.name} value={g.name}>
                    {g.name} ({g.path})
                  </option>
                ))}
              </Select>
              <Input
                label="Request Path"
                value={path}
                onChange={(e) => setPath(e.target.value)}
                placeholder="/router/v1/messages"
              />
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label className="text-sm font-medium">User-Agent Header</label>
                <span className="text-xs text-muted-foreground">Quick presets:</span>
              </div>
              <div className="flex flex-wrap gap-1.5 pb-1">
                {UA_PRESETS.map((preset) => (
                  <button
                    key={preset.label}
                    type="button"
                    onClick={() => setUserAgent(preset.ua)}
                    className={cn(
                      'rounded border px-2 py-0.5 text-xs transition-colors',
                      userAgent === preset.ua
                        ? 'border-primary bg-primary/10 text-primary'
                        : 'bg-background text-muted-foreground hover:bg-accent hover:text-accent-foreground'
                    )}
                  >
                    {preset.label}
                  </button>
                ))}
              </div>
              <input
                type="text"
                value={userAgent}
                onChange={(e) => setUserAgent(e.target.value)}
                placeholder="Enter User-Agent string..."
                className="flex h-9 w-full rounded-md border border-input bg-[var(--background)] px-3 py-1 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
              />
            </div>

            <div className="grid grid-cols-2 gap-3">
              <Input
                label="Optional Extra Header Name"
                value={extraHeaderKey}
                onChange={(e) => setExtraHeaderKey(e.target.value)}
                placeholder="e.g., originator"
              />
              <Input
                label="Optional Extra Header Value"
                value={extraHeaderVal}
                onChange={(e) => setExtraHeaderVal(e.target.value)}
                placeholder="e.g., codex_cli_rs"
              />
            </div>

            {error && <p className="text-sm text-red-500">{error}</p>}

            {testResult && (
              <div className="rounded-lg border bg-muted/20 p-3.5 space-y-3">
                <div>
                  <h4 className="mb-1.5 text-xs font-semibold uppercase text-muted-foreground">
                    1. Matched Tags ({testResult.tags.length})
                  </h4>
                  {testResult.tags.length > 0 ? (
                    <TagGroup tags={testResult.tags} showLabels={true} size="sm" />
                  ) : (
                    <p className="text-xs text-muted-foreground">No tags matched</p>
                  )}
                </div>

                <div className="border-t pt-2.5">
                  <h4 className="mb-1.5 text-xs font-semibold uppercase text-muted-foreground">
                    2. Routing Decision
                  </h4>
                  <div
                    className={cn(
                      'rounded-md border p-2.5 text-xs space-y-1.5',
                      isBlocked
                        ? 'border-red-500/40 bg-red-500/10'
                        : 'border-green-500/40 bg-green-500/10'
                    )}
                  >
                    <div className="flex items-center justify-between font-medium">
                      <span>
                        Action:{' '}
                        <strong className="uppercase">{testResult.routing.action}</strong>
                      </span>
                      {testResult.routing.rule_name && (
                        <span>Rule: {testResult.routing.rule_name}</span>
                      )}
                    </div>

                    {isBlocked ? (
                      <p className="text-red-600 dark:text-red-400">
                        HTTP {testResult.routing.block_status}: {testResult.routing.block_message}
                      </p>
                    ) : (
                      <div className="space-y-1 pt-1">
                        {(testResult.routing.targets || []).map((t, idx) => (
                          <div
                            key={idx}
                            className="flex items-center justify-between rounded bg-background/80 px-2 py-1"
                          >
                            <span>
                              #{idx + 1} <strong>{t.name || 'target'}</strong> →{' '}
                              <code>{t.upstream || '(empty)'}</code>
                            </span>
                            <span className="text-muted-foreground">
                              {t.has_api_key ? `Key override (${t.auth_header})` : 'Inbound auth'}
                            </span>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                </div>
              </div>
            )}
          </form>
        </ResizableDialogBody>
        <ResizableDialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            Close
          </Button>
          <Button type="submit" form="route-test-form" disabled={testing}>
            {testing ? 'Simulating...' : 'Simulate'}
          </Button>
        </ResizableDialogFooter>
      </ResizableDialogContent>
    </ResizableDialog>
  )
}
