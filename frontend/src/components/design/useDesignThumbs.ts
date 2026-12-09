import { useEffect, useState } from 'react'
import { api, authedRawFetch, type TaskPreviewCapture, type TaskPreviewImage } from '../../api/client'
import { thumbsForRevision, type DesignThumb } from './designThumbs'

/** Fetches the task's latest preview capture; ignores stale responses. */
export function useLatestCapture(taskId: string, refreshKey = 0): TaskPreviewCapture | null {
  const [capture, setCapture] = useState<TaskPreviewCapture | null>(null)
  useEffect(() => {
    let cancelled = false
    api.tasks
      .previews(taskId)
      .then((r) => !cancelled && setCapture(r.capture))
      .catch(() => !cancelled && setCapture(null))
    return () => {
      cancelled = true
    }
  }, [taskId, refreshKey])
  return capture
}

export function useDesignThumbs(taskId: string, rev: number | null, refreshKey = 0) {
  const capture = useLatestCapture(taskId, refreshKey)
  const thumbs: Map<string, DesignThumb> = rev === null ? new Map() : thumbsForRevision(capture, rev)
  return { thumbs, status: capture?.status ?? ('none' as const) }
}

/** Authed image as a blob URL (a bare <img src> cannot send Authorization). */
export function useBlobUrl(img: TaskPreviewImage): string | null {
  const [url, setUrl] = useState<string | null>(null)
  useEffect(() => {
    let cancelled = false
    let made: string | null = null
    authedRawFetch(api.uploads.downloadUrl(img.url.replace(/^.*\/uploads\//, '')))
      .then((res) => (res.ok ? res.blob() : null))
      .then((blob) => {
        if (cancelled || !blob) return
        made = URL.createObjectURL(blob)
        setUrl(made)
      })
      .catch(() => {})
    return () => {
      cancelled = true
      if (made) URL.revokeObjectURL(made)
    }
  }, [img.url])
  return url
}
