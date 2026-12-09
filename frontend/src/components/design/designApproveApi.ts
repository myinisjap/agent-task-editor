import { BASE, authedRawFetch, type DesignApproval } from '../../api/client'
import type { components } from '../../api/types'

export type DesignApproveRequest = components['schemas']['DesignApproveRequest']
export type DesignApproveTask = components['schemas']['DesignApproveTask']

async function postDesign(url: string, body?: unknown): Promise<DesignApproval> {
  const res = await authedRawFetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) {
    const err = await res.json().catch(() => ({ error: res.statusText }))
    const e = new Error(err.error ?? res.statusText) as Error & { status?: number }
    e.status = res.status
    throw e
  }
  return res.json()
}

// retryDesignSave calls POST /tasks/{id}/design/save (also enables saving with a path).
export function retryDesignSave(taskId: string, body?: { path?: string }): Promise<DesignApproval> {
  return postDesign(`${BASE}/tasks/${taskId}/design/save`, body)
}

// approveDesign calls POST /tasks/{id}/design/approve. api.design has no
// approve method (client.ts is outside this task's scope), so this mirrors
// request()'s error handling.
export async function approveDesign(taskId: string, body: DesignApproveRequest): Promise<DesignApproval> {
  const res = await authedRawFetch(`${BASE}/tasks/${taskId}/design/approve`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!res.ok) {
    const err = await res.json().catch(() => ({ error: res.statusText }))
    const e = new Error(err.error ?? res.statusText) as Error & { status?: number }
    e.status = res.status
    throw e
  }
  return res.json()
}
