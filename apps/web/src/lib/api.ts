import type { SpotifyCreds } from './creds'

export type Service = 'spotify' | 'deemix'

const ROOT = import.meta.env.VITE_API_ROOT ?? ''

function spotifyHeaders(c: SpotifyCreds): Record<string, string> {
  const h: Record<string, string> = {
    'X-Spotify-Username': c.username,
    'X-Spotify-Creds': c.data_b64,
    'X-Spotify-Device-ID': c.device_id,
  }
  if (c.client_id) h['X-Spotify-Client-ID'] = c.client_id
  return h
}

function deemixHeaders(arl: string) {
  return { 'X-Deemix-ARL': arl }
}

// errMessage extracts a user-facing message from a response body that
// may be plain text OR a {error:{code,message,detail}} envelope.
async function errMessage(r: Response): Promise<string> {
  const text = await r.text()
  try {
    const j = JSON.parse(text)
    if (j?.error?.message) return j.error.message
    if (typeof j?.error === 'string') return j.error
  } catch { /* not JSON */ }
  return text || `HTTP ${r.status}`
}

export async function searchSpotify(creds: SpotifyCreds, q: string, type = 'track,album,artist,playlist', limit = 20) {
  const u = `${ROOT}/api/spotify/search?q=${encodeURIComponent(q)}&type=${type}&limit=${limit}`
  const r = await fetch(u, { headers: spotifyHeaders(creds) })
  if (!r.ok) throw new Error(await errMessage(r))
  return r.json()
}

export async function searchDeemix(arl: string, q: string, type = 'track', limit = 20) {
  const u = `${ROOT}/api/deemix/search?q=${encodeURIComponent(q)}&type=${type}&limit=${limit}`
  const r = await fetch(u, { headers: deemixHeaders(arl) })
  if (!r.ok) throw new Error(await errMessage(r))
  return r.json()
}

export async function meSpotify(creds: SpotifyCreds) {
  const r = await fetch(`${ROOT}/api/spotify/me`, { headers: spotifyHeaders(creds) })
  if (!r.ok) throw new Error(await errMessage(r))
  return r.json()
}

export async function meDeemix(arl: string) {
  const r = await fetch(`${ROOT}/api/deemix/me`, { headers: deemixHeaders(arl) })
  if (!r.ok) throw new Error(await errMessage(r))
  return r.json()
}

export type DownloadOpts = {
  url: string
  format: string
  bitrate?: number
  lyrics?: boolean
  realtime?: boolean
}

export type JobAck = {
  job_id: string
  status_url: string
  events_url: string
  file_url: string
  status: string
}

export type JobProgress = {
  bytes: number
  total: number
  percent: number   // 0..1, -1 if unknown
  stage: string     // queued|metadata|stream|encode|tag|done
  note?: string
}

export type JobSnapshot = {
  id: string
  service: 'spotify' | 'deemix'
  status: 'queued' | 'running' | 'done' | 'error' | 'canceled'
  progress: JobProgress
  title?: string
  artist?: string
  album?: string
  filename?: string
  url?: string
  format?: string
  error?: { code: string; message: string; detail?: string }
  started_at: string
  completed_at?: string
}

export type ProgressCb = (snap: JobSnapshot) => void

async function startJob(url: string, headers: Record<string, string>, opts: DownloadOpts): Promise<JobAck> {
  const r = await fetch(url, {
    method: 'POST',
    headers: { ...headers, 'Content-Type': 'application/json' },
    body: JSON.stringify(opts),
  })
  if (!r.ok) throw new Error(await errMessage(r))
  return r.json()
}

export async function startSpotifyDownload(creds: SpotifyCreds, opts: DownloadOpts): Promise<JobAck> {
  return startJob(`${ROOT}/api/spotify/download`, spotifyHeaders(creds), opts)
}

export async function startDeemixDownload(arl: string, opts: DownloadOpts): Promise<JobAck> {
  return startJob(`${ROOT}/api/deemix/download`, deemixHeaders(arl), opts)
}

export type PlaylistAck = {
  playlist: { id: string; name: string; kind: string; total: number }
  jobs: Array<{ job_id: string; title: string; events_url: string; file_url: string; status_url: string }>
}

export async function startSpotifyPlaylist(creds: SpotifyCreds, opts: DownloadOpts): Promise<PlaylistAck> {
  const r = await fetch(`${ROOT}/api/spotify/playlist`, {
    method: 'POST',
    headers: { ...spotifyHeaders(creds), 'Content-Type': 'application/json' },
    body: JSON.stringify(opts),
  })
  if (!r.ok) throw new Error(await errMessage(r))
  return r.json()
}

export async function startDeemixPlaylist(arl: string, opts: DownloadOpts): Promise<PlaylistAck> {
  const r = await fetch(`${ROOT}/api/deemix/playlist`, {
    method: 'POST',
    headers: { ...deemixHeaders(arl), 'Content-Type': 'application/json' },
    body: JSON.stringify(opts),
  })
  if (!r.ok) throw new Error(await errMessage(r))
  return r.json()
}

/** Subscribe to SSE for a job. Resolves when status reaches done|error|canceled. */
function followJob(eventsUrl: string, onProgress?: ProgressCb): Promise<JobSnapshot> {
  return new Promise((resolve, reject) => {
    const es = new EventSource(ROOT + eventsUrl)
    let last: JobSnapshot | null = null
    es.addEventListener('snapshot', (ev) => {
      try {
        const snap = JSON.parse((ev as MessageEvent).data) as JobSnapshot
        last = snap
        onProgress?.(snap)
        if (snap.status === 'done') { es.close(); resolve(snap) }
        else if (snap.status === 'error' || snap.status === 'canceled') {
          es.close()
          reject(new Error(snap.error?.message ?? `job ${snap.status}`))
        }
      } catch (e) { /* keep stream open */ }
    })
    es.onerror = () => {
      // EventSource fires onerror on normal close too; only reject if
      // we never saw a terminal snapshot.
      if (!last || (last.status !== 'done' && last.status !== 'error' && last.status !== 'canceled')) {
        es.close()
        reject(new Error('SSE connection lost'))
      }
    }
  })
}

async function downloadFile(fileUrl: string, filename?: string) {
  const r = await fetch(ROOT + fileUrl)
  if (!r.ok) throw new Error(await errMessage(r))
  const cd = r.headers.get('Content-Disposition') ?? ''
  const m = /filename="([^"]+)"/.exec(cd)
  const name = filename ?? (m ? m[1] : 'track')
  const blob = await r.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

export async function downloadSpotify(creds: SpotifyCreds, opts: DownloadOpts, onProgress?: ProgressCb) {
  const ack = await startJob(`${ROOT}/api/spotify/download`, spotifyHeaders(creds), opts)
  const snap = await followJob(ack.events_url, onProgress)
  await downloadFile(ack.file_url, snap.filename)
  return snap
}

export async function downloadDeemix(arl: string, opts: DownloadOpts, onProgress?: ProgressCb) {
  const ack = await startJob(`${ROOT}/api/deemix/download`, deemixHeaders(arl), opts)
  const snap = await followJob(ack.events_url, onProgress)
  await downloadFile(ack.file_url, snap.filename)
  return snap
}
