import { useState, useEffect, useMemo } from 'react'
import { Plus, Trash2, Eye, EyeOff } from 'lucide-react'
import CreatableSelect from 'react-select/creatable'
import { components } from 'react-select'
import type { ClassNamesConfig, GroupBase, OptionProps } from 'react-select'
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
  useRoutingStore,
  RoutingRule,
  RouteTarget,
  RouteActionType,
  RouteStrategyType,
  AuthHeaderMode,
} from '../../store/routing-store'
import { useTaggingStore } from '../../store/tagging-store'
import { useGatewayStore } from '../../store/gateway-store'
import { useConnectionStore } from '../../store/connection-store'

interface SelectOption {
  value: string
  label: string
}

const selectClassNames: ClassNamesConfig<SelectOption, boolean, GroupBase<SelectOption>> = {
  control: (state) =>
    `!min-h-9 !rounded-md !border !border-input !bg-background !shadow-sm ${state.isFocused ? '!ring-1 !ring-ring !border-input' : ''}`,
  valueContainer: () => '!px-3 !py-0',
  input: () => '!m-0 !p-0 !text-sm',
  placeholder: () => '!text-muted-foreground !text-sm',
  singleValue: () => '!text-sm',
  multiValue: () => '!bg-accent !rounded !mr-1 !mb-1',
  multiValueLabel: () => '!text-sm !px-1.5 !py-0.5',
  multiValueRemove: () => '!rounded-r hover:!bg-destructive/20 hover:!text-destructive',
  menu: () => '!bg-popover !border !border-input !rounded-md !shadow-md !z-50',
  menuList: () => '!p-1',
  option: (state) =>
    `!rounded !px-2 !py-1.5 !text-sm !cursor-pointer ${state.isFocused ? '!bg-accent !text-accent-foreground' : ''} ${state.isSelected ? '!bg-primary !text-primary-foreground' : ''}`,
  indicatorSeparator: () => '!hidden',
  dropdownIndicator: () => '!p-1 !text-muted-foreground',
  clearIndicator: () => '!p-1 !text-muted-foreground hover:!text-foreground',
}

function CustomOption<IsMulti extends boolean>(
  props: OptionProps<SelectOption, IsMulti, GroupBase<SelectOption>>
) {
  return (
    <div
      onPointerDown={(e) => {
        e.preventDefault()
        e.stopPropagation()
        props.selectOption(props.data)
      }}
    >
      <components.Option {...props} />
    </div>
  )
}

function createEmptyTarget(index: number): RouteTarget {
  return {
    name: `target-${index + 1}`,
    upstream: '',
    api_key: '',
    auth_header: 'auto',
    enabled: true,
  }
}

interface RouteFormProps {
  open: boolean
  onClose: () => void
  rule: RoutingRule | null
}

export function RouteForm({ open, onClose, rule }: RouteFormProps) {
  const { createRule, updateRule, error } = useRoutingStore()
  const { rules: tagRules, fetchRules: fetchTagRules, actualTags, fetchActualTags } = useTaggingStore()
  const { gateways, fetchGateways } = useGatewayStore()
  const { apiUrl } = useConnectionStore()

  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [priority, setPriority] = useState(100)
  const [enabled, setEnabled] = useState(true)
  const [selectedGateways, setSelectedGateways] = useState<string[]>([])
  const [tags, setTags] = useState<string[]>([])
  const [tagOp, setTagOp] = useState<'all' | 'any'>('all')
  const [excludeTags, setExcludeTags] = useState<string[]>([])
  const [action, setAction] = useState<RouteActionType>('route')
  const [strategy, setStrategy] = useState<RouteStrategyType>('failover')
  const [targets, setTargets] = useState<RouteTarget[]>([createEmptyTarget(0)])
  const [visibleKeys, setVisibleKeys] = useState<Record<number, boolean>>({})
  const [blockStatus, setBlockStatus] = useState(403)
  const [blockMessage, setBlockMessage] = useState('Client User-Agent is not allowed')
  const [saving, setSaving] = useState(false)

  const isEditing = !!rule

  useEffect(() => {
    if (open) {
      fetchTagRules(apiUrl)
      fetchActualTags(apiUrl)
      fetchGateways(apiUrl)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [apiUrl, open])

  const availableTags = useMemo(() => {
    const tagSet = new Set<string>(['$a_claudecode', '$a_codex', '$a_opencode', '$a_droid', '$p_anthropic'])
    tagRules.forEach((r) => r.tags.forEach((t) => tagSet.add(t)))
    actualTags.forEach((t) => tagSet.add(t.name))
    return Array.from(tagSet).sort()
  }, [tagRules, actualTags])

  const gatewayOptions = useMemo(() => {
    return gateways.map((g) => ({ value: g.name, label: `${g.name} (${g.path})` }))
  }, [gateways])

  useEffect(() => {
    setVisibleKeys({})
    if (rule) {
      setName(rule.name)
      setDescription(rule.description || '')
      setPriority(rule.priority)
      setEnabled(rule.enabled)
      setSelectedGateways(rule.gateways || [])
      setTags(rule.tags || [])
      setTagOp(rule.tag_op || 'all')
      setExcludeTags(rule.exclude_tags || [])
      setAction(rule.action || 'route')
      setStrategy(rule.strategy || 'failover')
      setTargets(rule.targets && rule.targets.length > 0 ? rule.targets : [createEmptyTarget(0)])
      setBlockStatus(rule.block_status || 403)
      setBlockMessage(rule.block_message || 'Client User-Agent is not allowed')
    } else {
      setName('')
      setDescription('')
      setPriority(100)
      setEnabled(true)
      setSelectedGateways([])
      setTags([])
      setTagOp('all')
      setExcludeTags([])
      setAction('route')
      setStrategy('failover')
      setTargets([createEmptyTarget(0)])
      setBlockStatus(403)
      setBlockMessage('Client User-Agent is not allowed')
    }
  }, [rule, open])

  const updateTarget = (index: number, updates: Partial<RouteTarget>) => {
    setTargets((prev) => {
      const next = [...prev]
      next[index] = { ...next[index], ...updates }
      return next
    })
  }

  const addTarget = () => {
    setTargets((prev) => [...prev, createEmptyTarget(prev.length)])
  }

  const removeTarget = (index: number) => {
    setTargets((prev) => prev.filter((_, i) => i !== index))
  }

  const toggleKeyVisibility = (index: number) => {
    setVisibleKeys((prev) => ({ ...prev, [index]: !prev[index] }))
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)

    const payload: RoutingRule = {
      name: name.trim(),
      description: description.trim() || undefined,
      priority,
      enabled,
      gateways: selectedGateways.length > 0 ? selectedGateways : undefined,
      tags: tags.length > 0 ? tags : undefined,
      tag_op: tags.length > 1 ? tagOp : 'all',
      exclude_tags: excludeTags.length > 0 ? excludeTags : undefined,
      action,
    }

    if (action === 'route') {
      payload.strategy = strategy
      payload.targets = targets.map((t, idx) => ({
        name: t.name?.trim() || `target-${idx + 1}`,
        upstream: t.upstream?.trim() || undefined,
        api_key: t.api_key?.trim() || undefined,
        auth_header: t.auth_header || 'auto',
        enabled: t.enabled !== false,
      }))
    } else {
      payload.block_status = blockStatus || 403
      payload.block_message = blockMessage.trim() || 'Client User-Agent is not allowed'
    }

    const success = isEditing
      ? await updateRule(apiUrl, rule.name, payload)
      : await createRule(apiUrl, payload)

    setSaving(false)
    if (success) {
      onClose()
    }
  }

  return (
    <ResizableDialog open={open} onOpenChange={(o) => !o && onClose()}>
      <ResizableDialogContent defaultWidth={600} defaultHeight={680} minWidth={480} minHeight={520}>
        <ResizableDialogHeader>
          <ResizableDialogTitle>
            {isEditing ? 'Edit Routing Rule' : 'Add Routing Rule'}
          </ResizableDialogTitle>
        </ResizableDialogHeader>
        <ResizableDialogBody>
          <form id="routing-form" onSubmit={handleSubmit} className="space-y-4">
            <div className="grid grid-cols-3 gap-3">
              <div className="col-span-2">
                <Input
                  label="Rule Name"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="e.g., codex_to_pool_a"
                  required
                  disabled={isEditing}
                />
              </div>
              <Input
                label="Priority"
                type="number"
                value={priority}
                onChange={(e) => setPriority(parseInt(e.target.value, 10) || 0)}
                required
              />
            </div>

            <Input
              label="Description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="Optional note (e.g., Route Codex CLI to sub2api Pool A)"
            />

            <div className="flex items-center justify-between gap-4">
              <Checkbox label="Enabled" checked={enabled} onChange={setEnabled} />
              <div className="w-64">
                <Select
                  label="Action"
                  value={action}
                  onChange={(e) => setAction(e.target.value as RouteActionType)}
                >
                  <option value="route">Route to Upstream / Account Pool</option>
                  <option value="block">Block Request (Reject HTTP Error)</option>
                </Select>
              </div>
            </div>

            <div className="rounded-md border bg-muted/20 p-3 space-y-3">
              <h4 className="text-xs font-semibold uppercase text-muted-foreground">
                Match Conditions
              </h4>

              <div>
                <label className="mb-1.5 block text-sm font-medium">Gateways</label>
                <CreatableSelect<SelectOption, true>
                  isMulti
                  isClearable
                  options={gatewayOptions}
                  value={selectedGateways.map((g) => ({ value: g, label: g }))}
                  onChange={(opts) => setSelectedGateways(opts.map((o) => o.value))}
                  onCreateOption={(val) => setSelectedGateways([...selectedGateways, val])}
                  placeholder="Leave empty to match all gateways..."
                  classNames={selectClassNames}
                  components={{ Option: CustomOption }}
                  unstyled
                />
              </div>

              <div>
                <div className="mb-1.5 flex items-center justify-between">
                  <label className="text-sm font-medium">Required Tags</label>
                  {tags.length > 1 && (
                    <Select
                      value={tagOp}
                      onChange={(e) => setTagOp(e.target.value as 'all' | 'any')}
                      className="h-7 w-40 py-0 text-xs"
                    >
                      <option value="all">Match ALL (AND)</option>
                      <option value="any">Match ANY (OR)</option>
                    </Select>
                  )}
                </div>
                <CreatableSelect<SelectOption, true>
                  isMulti
                  isClearable
                  options={availableTags.map((t) => ({ value: t, label: t }))}
                  value={tags.map((t) => ({ value: t, label: t }))}
                  onChange={(opts) => setTags(opts.map((o) => o.value))}
                  onCreateOption={(val) => setTags([...tags, val])}
                  placeholder="e.g., $a_claudecode, $a_codex, or custom UA tag..."
                  classNames={selectClassNames}
                  components={{ Option: CustomOption }}
                  unstyled
                />
                <p className="mt-1 text-xs text-muted-foreground">
                  Leave empty to match any request (catch-all rule).
                </p>
              </div>

              <div>
                <label className="mb-1.5 block text-sm font-medium">Exclude Tags</label>
                <CreatableSelect<SelectOption, true>
                  isMulti
                  isClearable
                  options={availableTags.map((t) => ({ value: t, label: t }))}
                  value={excludeTags.map((t) => ({ value: t, label: t }))}
                  onChange={(opts) => setExcludeTags(opts.map((o) => o.value))}
                  onCreateOption={(val) => setExcludeTags([...excludeTags, val])}
                  placeholder="Optional tags to exclude..."
                  classNames={selectClassNames}
                  components={{ Option: CustomOption }}
                  unstyled
                />
              </div>
            </div>

            {action === 'route' ? (
              <div className="space-y-3">
                <Select
                  label="Multi-Target Dispatch & Failover Strategy"
                  value={strategy}
                  onChange={(e) => setStrategy(e.target.value as RouteStrategyType)}
                >
                  <option value="failover">
                    Priority Failover (Try #1 first, auto-switch on 429 / 5xx)
                  </option>
                  <option value="round_robin">
                    Round Robin + Failover (Balance across targets, auto-switch on 429 / 5xx)
                  </option>
                </Select>

                <div>
                  <div className="mb-2 flex items-center justify-between">
                    <label className="text-sm font-medium">Upstream Targets / Keys</label>
                    <button
                      type="button"
                      onClick={addTarget}
                      className="flex items-center gap-1 rounded border bg-background px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-accent hover:text-accent-foreground"
                    >
                      <Plus className="h-3 w-3" /> Add Target
                    </button>
                  </div>

                  <div className="space-y-3">
                    {targets.map((target, idx) => (
                      <div key={idx} className="rounded-md border bg-muted/20 p-3 space-y-2.5">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-xs font-semibold text-muted-foreground">
                            Target #{idx + 1}
                          </span>
                          <div className="flex items-center gap-3">
                            <Checkbox
                              label="Enabled"
                              checked={target.enabled !== false}
                              onChange={(checked) => updateTarget(idx, { enabled: checked })}
                            />
                            {targets.length > 1 && (
                              <button
                                type="button"
                                onClick={() => removeTarget(idx)}
                                className="rounded p-1 text-muted-foreground hover:bg-red-500/10 hover:text-red-500"
                                title="Remove target"
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </button>
                            )}
                          </div>
                        </div>

                        <div className="grid grid-cols-2 gap-2.5">
                          <Input
                            label="Target Label"
                            value={target.name || ''}
                            onChange={(e) => updateTarget(idx, { name: e.target.value })}
                            placeholder="e.g., sub2api-pool-a"
                          />
                          <Select
                            label="Auth Header Mode"
                            value={target.auth_header || 'auto'}
                            onChange={(e) =>
                              updateTarget(idx, { auth_header: e.target.value as AuthHeaderMode })
                            }
                          >
                            <option value="auto">Auto (Match Inbound Auth Header)</option>
                            <option value="authorization">Authorization: Bearer</option>
                            <option value="x-api-key">X-Api-Key (Anthropic)</option>
                            <option value="both">Both Authorization &amp; X-Api-Key</option>
                          </Select>
                        </div>

                        <Input
                          label="Upstream Base URL (Optional)"
                          value={target.upstream || ''}
                          onChange={(e) => updateTarget(idx, { upstream: e.target.value })}
                          placeholder="Leave empty to inherit Gateway Upstream (e.g., http://127.0.0.1:8080)"
                        />

                        <div className="space-y-1.5">
                          <label className="text-sm font-medium">API Key Override (Optional)</label>
                          <div className="relative flex items-center">
                            <input
                              type={visibleKeys[idx] ? 'text' : 'password'}
                              value={target.api_key || ''}
                              onChange={(e) => updateTarget(idx, { api_key: e.target.value })}
                              placeholder="sk-... (leave empty to forward incoming key)"
                              className="flex h-9 w-full rounded-md border border-input bg-[var(--background)] px-3 py-1 pr-9 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
                            />
                            <button
                              type="button"
                              onClick={() => toggleKeyVisibility(idx)}
                              className="absolute right-2 rounded p-1 text-muted-foreground hover:text-foreground"
                              title={visibleKeys[idx] ? 'Hide API Key' : 'Show API Key'}
                            >
                              {visibleKeys[idx] ? (
                                <EyeOff className="h-3.5 w-3.5" />
                              ) : (
                                <Eye className="h-3.5 w-3.5" />
                              )}
                            </button>
                          </div>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              </div>
            ) : (
              <div className="rounded-md border border-red-500/30 bg-red-500/5 p-3 space-y-3">
                <Input
                  label="HTTP Status Code"
                  type="number"
                  min={400}
                  max={599}
                  value={blockStatus}
                  onChange={(e) => setBlockStatus(parseInt(e.target.value, 10) || 403)}
                  required
                />
                <Input
                  label="Reject Error Message"
                  value={blockMessage}
                  onChange={(e) => setBlockMessage(e.target.value)}
                  placeholder="Client User-Agent is not allowed"
                  required
                />
              </div>
            )}

            {error && <p className="text-sm text-red-500">{error}</p>}
          </form>
        </ResizableDialogBody>
        <ResizableDialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="routing-form" disabled={saving}>
            {saving ? 'Saving...' : isEditing ? 'Update' : 'Create'}
          </Button>
        </ResizableDialogFooter>
      </ResizableDialogContent>
    </ResizableDialog>
  )
}
