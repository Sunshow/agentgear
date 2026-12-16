import { useEffect } from 'react'
import { Plus, Pencil, Trash2, FlaskConical, ShieldAlert, ArrowRightLeft, KeyRound } from 'lucide-react'
import { useRoutingStore, RoutingRule } from '../../store/routing-store'
import { useConnectionStore } from '../../store/connection-store'
import { PageContainer } from '../layout/PageContainer'
import { TagBadge } from '../ui/tag-badge'
import { cn } from '../../lib/utils'
import { RouteForm } from './RouteForm'
import { RouteTestDialog } from './RouteTestDialog'

export function RouteList() {
  const {
    rules,
    loading,
    fetchRules,
    deleteRule,
    updateRule,
    showForm,
    setShowForm,
    editingRule,
    setEditingRule,
    showTestDialog,
    setShowTestDialog,
  } = useRoutingStore()
  const { apiUrl } = useConnectionStore()

  useEffect(() => {
    fetchRules(apiUrl)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [apiUrl])

  const handleAdd = () => {
    setEditingRule(null)
    setShowForm(true)
  }

  const handleEdit = (rule: RoutingRule) => {
    setEditingRule(rule)
    setShowForm(true)
  }

  const handleToggleEnabled = async (rule: RoutingRule) => {
    await updateRule(apiUrl, rule.name, { ...rule, enabled: !rule.enabled })
  }

  const handleDelete = async (name: string) => {
    if (confirm(`Are you sure you want to delete routing rule "${name}"?`)) {
      await deleteRule(apiUrl, name)
    }
  }

  const handleCloseForm = () => {
    setShowForm(false)
    setEditingRule(null)
  }

  if (loading) {
    return (
      <div className="flex h-full items-center justify-center text-muted-foreground">
        Loading...
      </div>
    )
  }

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center justify-between border-b px-4 py-2">
        <div>
          <h2 className="text-sm font-semibold">Routing & Shunting Rules</h2>
        </div>
        <div className="flex items-center gap-2">
          <button
            onClick={() => setShowTestDialog(true)}
            className="flex h-7 items-center gap-1 rounded-md border bg-background px-2 text-xs font-medium text-muted-foreground hover:bg-accent hover:text-accent-foreground"
            title="Test User-Agent & Tag Routing"
          >
            <FlaskConical className="h-3.5 w-3.5" />
            Test UA / Route
          </button>
          <button
            onClick={handleAdd}
            className="flex h-7 items-center gap-1 rounded-md border bg-background px-2 text-xs font-medium text-muted-foreground hover:bg-accent hover:text-accent-foreground"
          >
            <Plus className="h-3.5 w-3.5" />
            Add Route
          </button>
        </div>
      </div>

      <PageContainer className="p-4">
        <div className="mb-4 rounded-lg border bg-muted/20 p-3 text-xs text-muted-foreground">
          Rules are evaluated by <strong>Priority</strong> (smaller value runs first) after Tagging Rules match
          request headers (such as <code>User-Agent</code>). Built-in UA tags include{' '}
          <code>$a_claudecode</code>, <code>$a_codex</code>, <code>$a_opencode</code>, and <code>$a_droid</code>,
          or define custom UA tags in <strong>Tagging Rules</strong>.
        </div>

        {rules.length === 0 ? (
          <div className="flex h-64 flex-col items-center justify-center text-center text-muted-foreground">
            <p className="text-sm">No routing rules configured</p>
            <p className="mt-1 text-xs">
              Click &quot;Add Route&quot; to shunt or restrict requests by User-Agent / tags
            </p>
          </div>
        ) : (
          <div className="space-y-3">
            {rules.map((rule) => {
              const isBlock = rule.action === 'block'
              return (
                <div
                  key={rule.name}
                  className={cn(
                    'rounded-lg border p-4',
                    !rule.enabled
                      ? 'border-muted bg-muted/30 opacity-75'
                      : isBlock
                        ? 'border-red-500/30 bg-red-500/5'
                        : 'border-indigo-500/30 bg-indigo-500/5'
                  )}
                >
                  <div className="flex items-center justify-between">
                    <div className="flex flex-wrap items-center gap-2">
                      {isBlock ? (
                        <ShieldAlert className="h-4 w-4 text-red-500" />
                      ) : (
                        <ArrowRightLeft className="h-4 w-4 text-indigo-500" />
                      )}
                      <span className="font-medium">{rule.name}</span>
                      <span
                        className={cn(
                          'rounded px-1.5 py-0.5 text-xs font-medium',
                          isBlock
                            ? 'bg-red-500/20 text-red-600 dark:text-red-400'
                            : 'bg-indigo-500/20 text-indigo-600 dark:text-indigo-400'
                        )}
                      >
                        {isBlock
                          ? `Block (${rule.block_status || 403})`
                          : `Route (${rule.strategy === 'round_robin' ? 'Round Robin + Failover' : 'Priority Failover'})`}
                      </span>
                      <button
                        type="button"
                        onClick={() => handleToggleEnabled(rule)}
                        className={cn(
                          'rounded px-1.5 py-0.5 text-xs transition-colors',
                          rule.enabled
                            ? 'bg-green-500/20 text-green-600 hover:bg-green-500/30 dark:text-green-400'
                            : 'bg-muted text-muted-foreground hover:bg-accent'
                        )}
                        title="Click to toggle enabled"
                      >
                        {rule.enabled ? 'Enabled' : 'Disabled'}
                      </button>
                    </div>
                    <div className="flex items-center gap-1">
                      <span className="mr-2 text-xs text-muted-foreground">Priority: {rule.priority}</span>
                      <button
                        onClick={() => handleEdit(rule)}
                        className="rounded p-1.5 text-muted-foreground hover:bg-accent hover:text-accent-foreground"
                        title="Edit"
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </button>
                      <button
                        onClick={() => handleDelete(rule.name)}
                        className="rounded p-1.5 text-muted-foreground hover:bg-red-500/10 hover:text-red-500"
                        title="Delete"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>

                  {rule.description && (
                    <p className="mt-1 text-xs text-muted-foreground">{rule.description}</p>
                  )}

                  <div className="mt-3 space-y-1.5 text-xs">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-muted-foreground">Gateways:</span>
                      {rule.gateways && rule.gateways.length > 0 ? (
                        rule.gateways.map((gw) => (
                          <code key={gw} className="rounded bg-muted px-1.5 py-0.5">
                            {gw}
                          </code>
                        ))
                      ) : (
                        <span className="italic text-muted-foreground">All Gateways</span>
                      )}
                    </div>

                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-muted-foreground">
                        Match Tags ({rule.tag_op === 'any' ? 'ANY' : 'ALL'}):
                      </span>
                      {rule.tags && rule.tags.length > 0 ? (
                        rule.tags.map((tag) => <TagBadge key={tag} tag={tag} size="xs" />)
                      ) : (
                        <span className="italic text-muted-foreground">Any Request (Catch-all)</span>
                      )}
                    </div>

                    {rule.exclude_tags && rule.exclude_tags.length > 0 && (
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-muted-foreground">Exclude Tags:</span>
                        {rule.exclude_tags.map((tag) => (
                          <TagBadge key={tag} tag={tag} size="xs" />
                        ))}
                      </div>
                    )}

                    {isBlock ? (
                      <div className="flex items-center gap-2 pt-1">
                        <span className="text-muted-foreground">Reject Message:</span>
                        <code className="rounded bg-muted px-1.5 py-0.5">
                          {rule.block_message || 'Request blocked by AgentGear routing policy'}
                        </code>
                      </div>
                    ) : (
                      <div className="pt-1">
                        <span className="text-muted-foreground">
                          Targets ({rule.targets?.length || 0}):
                        </span>
                        <div className="mt-1.5 space-y-1">
                          {(rule.targets || []).map((t, idx) => (
                            <div
                              key={idx}
                              className={cn(
                                'flex flex-wrap items-center justify-between gap-2 rounded border bg-background/60 px-2.5 py-1.5',
                                t.enabled === false && 'opacity-50'
                              )}
                            >
                              <div className="flex flex-wrap items-center gap-2">
                                <span className="font-mono text-[11px] text-muted-foreground">
                                  #{idx + 1}
                                </span>
                                {t.name && <span className="font-medium">{t.name}</span>}
                                <code className="rounded bg-muted px-1.5 py-0.5">
                                  {t.upstream || '(inherit gateway upstream)'}
                                </code>
                              </div>
                              <div className="flex items-center gap-1.5">
                                {t.api_key ? (
                                  <span className="inline-flex items-center gap-1 rounded bg-amber-500/15 px-1.5 py-0.5 text-[11px] text-amber-700 dark:text-amber-400">
                                    <KeyRound className="h-3 w-3" />
                                    Key ({t.auth_header || 'auto'})
                                  </span>
                                ) : (
                                  <span className="text-[11px] text-muted-foreground">
                                    Passthrough Auth
                                  </span>
                                )}
                                {t.enabled === false && (
                                  <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
                                    Disabled
                                  </span>
                                )}
                              </div>
                            </div>
                          ))}
                        </div>
                      </div>
                    )}
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </PageContainer>

      <RouteForm open={showForm} onClose={handleCloseForm} rule={editingRule} />
      <RouteTestDialog open={showTestDialog} onClose={() => setShowTestDialog(false)} />
    </div>
  )
}
