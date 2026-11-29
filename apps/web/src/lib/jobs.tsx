// Global download-jobs context.
//
// Why this exists: jobs are kicked off from /search (or anywhere) but
// the user navigates around the app while they run. The sidebar
// rendered in App.tsx needs to render every job from every page,
// which means the job list and SSE subscriptions can't live inside
// any single route component.
//
// We keep one EventSource per active job (created lazily) and tear
// it down once the job reaches a terminal state. Job ids are also
// stashed in sessionStorage so a soft reload restores subscriptions.

import {
  createContext, useCallback, useContext, useEffect, useRef, useState,
} from 'react'
import type { ReactNode } from 'react'
import type { JobAck, JobSnapshot } from './api'

type Service = JobSnapshot['service']

type JobsCtx = {
  jobs: JobSnapshot[]
  add: (ack: JobAck, svc: Service, seed?: Partial<JobSnapshot>) => void
  remove: (id: string) => void
  cancel: (id: string) => Promise<void>
  clearFinished: () => void
}

const Ctx = createContext<JobsCtx | null>(null)

const STORAGE_KEY = 'laya.jobs.subscribed'

type Tracked = { id: string; service: Service; events_url: string; file_url: string; status_url: string }

function loadTracked(): Tracked[] {
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY)
    if (!raw) return []
    const v = JSON.parse(raw)
    return Array.isArray(v) ? v : []
  } catch { return [] }
}

function saveTracked(t: Tracked[]) {
  try { sessionStorage.setItem(STORAGE_KEY, JSON.stringify(t)) } catch {}
}

export function JobsProvider({ children }: { children: ReactNode }) {
  const [jobs, setJobs] = useState<JobSnapshot[]>([])
  const tracked = useRef<Map<string, Tracked>>(new Map())
  const sources = useRef<Map<string, EventSource>>(new Map())
  const downloadedOnce = useRef<Set<string>>(new Set())

  const upsert = useCallback((snap: JobSnapshot) => {
    setJobs((prev) => {
      const idx = prev.findIndex((j) => j.id === snap.id)
      if (idx < 0) return [...prev, snap]
      const next = prev.slice()
      next[idx] = snap
      return next
    })
  }, [])

  const subscribe = useCallback((t: Tracked) => {
    if (sources.current.has(t.id)) return
    const es = new EventSource(t.events_url)
    sources.current.set(t.id, es)
    es.addEventListener('snapshot', (ev) => {
      try {
        const snap = JSON.parse((ev as MessageEvent).data) as JobSnapshot
        upsert(snap)
        if (snap.status === 'done' && !downloadedOnce.current.has(snap.id)) {
          downloadedOnce.current.add(snap.id)
          // Auto-trigger file save via hidden anchor.
          const a = document.createElement('a')
          a.href = t.file_url
          a.download = snap.filename ?? 'track'
          document.body.appendChild(a); a.click(); a.remove()
          // Stop subscribing once done.
          es.close()
          sources.current.delete(snap.id)
        }
        if (snap.status === 'error' || snap.status === 'canceled') {
          es.close()
          sources.current.delete(snap.id)
        }
      } catch { /* keep stream */ }
    })
    es.onerror = () => {
      // EventSource auto-reconnects; only close on genuine death.
      // If we never received a snapshot we still keep retrying — silent.
    }
  }, [upsert])

  // Restore subscriptions on mount.
  useEffect(() => {
    const t = loadTracked()
    t.forEach((entry) => {
      tracked.current.set(entry.id, entry)
      // Seed a placeholder snapshot so the row shows immediately.
      upsert({
        id: entry.id,
        service: entry.service,
        status: 'queued',
        progress: { bytes: 0, total: 0, percent: -1, stage: 'queued' },
        started_at: new Date().toISOString(),
      })
      subscribe(entry)
    })
    return () => {
      sources.current.forEach((es) => es.close())
      sources.current.clear()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const persist = useCallback(() => {
    saveTracked(Array.from(tracked.current.values()))
  }, [])

  const add = useCallback((ack: JobAck, svc: Service, seed?: Partial<JobSnapshot>) => {
    const entry: Tracked = {
      id: ack.job_id, service: svc,
      events_url: ack.events_url, file_url: ack.file_url, status_url: ack.status_url,
    }
    tracked.current.set(entry.id, entry)
    persist()
    upsert({
      id: ack.job_id,
      service: svc,
      status: 'queued',
      progress: { bytes: 0, total: 0, percent: -1, stage: 'queued' },
      started_at: new Date().toISOString(),
      ...seed,
    })
    subscribe(entry)
  }, [persist, subscribe, upsert])

  const remove = useCallback((id: string) => {
    sources.current.get(id)?.close()
    sources.current.delete(id)
    tracked.current.delete(id)
    persist()
    setJobs((prev) => prev.filter((j) => j.id !== id))
  }, [persist])

  const cancel = useCallback(async (id: string) => {
    const t = tracked.current.get(id)
    if (!t) return
    try {
      await fetch(t.status_url, { method: 'DELETE' })
    } catch { /* best-effort */ }
    sources.current.get(id)?.close()
    sources.current.delete(id)
    tracked.current.delete(id)
    persist()
    setJobs((prev) => prev.map((j) =>
      j.id === id ? { ...j, status: 'canceled', error: { code: 'canceled', message: 'canceled by user' } } : j
    ))
  }, [persist])

  const clearFinished = useCallback(() => {
    setJobs((prev) => {
      const keep = prev.filter((j) => j.status !== 'done' && j.status !== 'error' && j.status !== 'canceled')
      // Drop tracked entries we're removing.
      prev.forEach((j) => {
        if (!keep.includes(j)) tracked.current.delete(j.id)
      })
      persist()
      return keep
    })
  }, [persist])

  return (
    <Ctx.Provider value={{ jobs, add, remove, cancel, clearFinished }}>
      {children}
    </Ctx.Provider>
  )
}

export function useJobs() {
  const v = useContext(Ctx)
  if (!v) throw new Error('useJobs must be inside <JobsProvider>')
  return v
}
