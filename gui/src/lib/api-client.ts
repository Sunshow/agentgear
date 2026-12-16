import { useAuthStore } from '../store/auth-store'

export async function apiFetch(input: string, init: RequestInit = {}): Promise<Response> {
  const token = useAuthStore.getState().token
  const headers = new Headers(init.headers || {})

  if (token && !headers.has('Authorization')) {
    headers.set('Authorization', `Bearer ${token}`)
  }

  const res = await fetch(input, {
    ...init,
    headers,
    credentials: init.credentials ?? 'include',
  })

  if (res.status === 401) {
    useAuthStore.getState().markUnauthorized()
  }

  return res
}
