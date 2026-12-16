import { create } from 'zustand'
import { useLogStore } from './log-store'
import { apiFetch } from '../lib/api-client'

export type RouteActionType = 'route' | 'block'
export type RouteStrategyType = 'failover' | 'round_robin'
export type AuthHeaderMode = 'auto' | 'authorization' | 'x-api-key' | 'both'

export interface RouteTarget {
  name?: string
  upstream?: string
  api_key?: string
  auth_header?: AuthHeaderMode
  headers?: Record<string, string>
  enabled?: boolean
}

export interface RoutingRule {
  name: string
  description?: string
  priority: number
  enabled: boolean
  gateways?: string[]
  tags?: string[]
  tag_op?: 'all' | 'any'
  exclude_tags?: string[]
  action: RouteActionType
  strategy?: RouteStrategyType
  retry_statuses?: number[]
  targets?: RouteTarget[]
  block_status?: number
  block_message?: string
}

export interface RedactedTargetPreview {
  name?: string
  upstream: string
  has_api_key: boolean
  auth_header: AuthHeaderMode
  headers?: Record<string, string>
}

export interface RouteSimulationResult {
  matched_tag_rules: string[]
  tags: string[]
  routing: {
    matched: boolean
    rule_name?: string
    action: string
    strategy?: string
    targets?: RedactedTargetPreview[]
    block_status?: number
    block_message?: string
  }
}

interface RoutingState {
  rules: RoutingRule[]
  loading: boolean
  error: string | null
  editingRule: RoutingRule | null
  showForm: boolean
  showTestDialog: boolean
  testing: boolean
  testResult: RouteSimulationResult | null

  fetchRules: (apiUrl: string) => Promise<void>
  createRule: (apiUrl: string, rule: RoutingRule) => Promise<boolean>
  updateRule: (apiUrl: string, name: string, rule: RoutingRule) => Promise<boolean>
  deleteRule: (apiUrl: string, name: string) => Promise<boolean>
  simulateRouting: (
    apiUrl: string,
    payload: {
      gateway: string
      method: string
      path: string
      headers: Record<string, string>
      body?: string
    }
  ) => Promise<RouteSimulationResult | null>
  setEditingRule: (rule: RoutingRule | null) => void
  setShowForm: (show: boolean) => void
  setShowTestDialog: (show: boolean) => void
  clearTestResult: () => void
}

export const useRoutingStore = create<RoutingState>((set, get) => ({
  rules: [],
  loading: false,
  error: null,
  editingRule: null,
  showForm: false,
  showTestDialog: false,
  testing: false,
  testResult: null,

  fetchRules: async (apiUrl: string) => {
    set({ loading: true, error: null })
    const url = `${apiUrl}/api/routing/rules`
    const startTime = Date.now()
    try {
      const res = await apiFetch(url)
      const data = await res.json()
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'GET',
        url,
        status: res.ok ? 'success' : 'error',
        statusCode: res.status,
        duration,
        response: { body: data },
      })
      set({ rules: data.rules || [], loading: false })
    } catch (e) {
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'GET',
        url,
        status: 'error',
        duration,
        error: e instanceof Error ? e.message : 'Unknown error',
      })
      set({ error: 'Failed to fetch routing rules', loading: false })
    }
  },

  createRule: async (apiUrl: string, rule: RoutingRule) => {
    set({ error: null })
    const url = `${apiUrl}/api/routing/rules`
    const startTime = Date.now()
    try {
      const res = await apiFetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(rule),
      })
      const data = await res.json()
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'POST',
        url,
        status: res.ok ? 'success' : 'error',
        statusCode: res.status,
        duration,
        response: { body: data },
      })
      if (!res.ok) {
        set({ error: data.error || 'Failed to create routing rule' })
        return false
      }
      await get().fetchRules(apiUrl)
      return true
    } catch (e) {
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'POST',
        url,
        status: 'error',
        duration,
        error: e instanceof Error ? e.message : 'Unknown error',
      })
      set({ error: 'Failed to create routing rule' })
      return false
    }
  },

  updateRule: async (apiUrl: string, name: string, rule: RoutingRule) => {
    set({ error: null })
    const url = `${apiUrl}/api/routing/rules/${encodeURIComponent(name)}`
    const startTime = Date.now()
    try {
      const res = await apiFetch(url, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(rule),
      })
      const data = await res.json()
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'PUT',
        url,
        status: res.ok ? 'success' : 'error',
        statusCode: res.status,
        duration,
        response: { body: data },
      })
      if (!res.ok) {
        set({ error: data.error || 'Failed to update routing rule' })
        return false
      }
      await get().fetchRules(apiUrl)
      return true
    } catch (e) {
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'PUT',
        url,
        status: 'error',
        duration,
        error: e instanceof Error ? e.message : 'Unknown error',
      })
      set({ error: 'Failed to update routing rule' })
      return false
    }
  },

  deleteRule: async (apiUrl: string, name: string) => {
    set({ error: null })
    const url = `${apiUrl}/api/routing/rules/${encodeURIComponent(name)}`
    const startTime = Date.now()
    try {
      const res = await apiFetch(url, { method: 'DELETE' })
      const duration = Date.now() - startTime
      let data = null
      if (!res.ok) {
        data = await res.json()
      }
      useLogStore.getState().addLog({
        method: 'DELETE',
        url,
        status: res.ok ? 'success' : 'error',
        statusCode: res.status,
        duration,
        response: data ? { body: data } : undefined,
      })
      if (!res.ok) {
        set({ error: data?.error || 'Failed to delete routing rule' })
        return false
      }
      await get().fetchRules(apiUrl)
      return true
    } catch (e) {
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'DELETE',
        url,
        status: 'error',
        duration,
        error: e instanceof Error ? e.message : 'Unknown error',
      })
      set({ error: 'Failed to delete routing rule' })
      return false
    }
  },

  simulateRouting: async (apiUrl, payload) => {
    set({ testing: true, error: null })
    const url = `${apiUrl}/api/routing/test`
    const startTime = Date.now()
    try {
      const res = await apiFetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      })
      const data = await res.json()
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'POST',
        url,
        status: res.ok ? 'success' : 'error',
        statusCode: res.status,
        duration,
        request: { body: payload },
        response: { body: data },
      })
      if (!res.ok) {
        set({ testing: false, error: data.error || 'Simulation failed' })
        return null
      }
      const result = data as RouteSimulationResult
      set({ testing: false, testResult: result })
      return result
    } catch (e) {
      const duration = Date.now() - startTime
      useLogStore.getState().addLog({
        method: 'POST',
        url,
        status: 'error',
        duration,
        error: e instanceof Error ? e.message : 'Unknown error',
      })
      set({ testing: false, error: 'Failed to run simulation' })
      return null
    }
  },

  setEditingRule: (rule) => set({ editingRule: rule, error: null }),
  setShowForm: (show) => set({ showForm: show, editingRule: show ? get().editingRule : null, error: null }),
  setShowTestDialog: (show) => set({ showTestDialog: show }),
  clearTestResult: () => set({ testResult: null }),
}))
