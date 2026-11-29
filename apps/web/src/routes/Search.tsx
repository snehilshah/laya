import { useState } from 'react'
import { toast } from 'sonner'
import clsx from 'clsx'
import { Link } from 'react-router-dom'
import { useCreds } from '../lib/creds'
import { useJobs } from '../lib/jobs'
import {
  searchSpotify, searchDeemix,
  startSpotifyDownload, startDeemixDownload,
  startSpotifyPlaylist, startDeemixPlaylist,
} from '../lib/api'

type Tab = 'spotify' | 'deezer'

type Track = {
  id: string
  title: string
  artist: string
  album: string
  cover: string
  url: string
  duration?: number
}

// Detect playlist/album URL vs free-text query.
function detectURLKind(s: string): { service: Tab; kind: 'track' | 'playlist' | 'album' } | null {
  const t = s.trim()
  let m
  m = t.match(/open\.spotify\.com\/(track|album|playlist)\/([A-Za-z0-9]+)/)
  if (m) return { service: 'spotify', kind: m[1] as 'track' | 'playlist' | 'album' }
  m = t.match(/spotify:(track|album|playlist):([A-Za-z0-9]+)/)
  if (m) return { service: 'spotify', kind: m[1] as 'track' | 'playlist' | 'album' }
  m = t.match(/deezer\.com\/(?:[a-z]+\/)?(track|album|playlist)\/(\d+)/)
  if (m) return { service: 'deezer', kind: m[1] as 'track' | 'playlist' | 'album' }
  return null
}

export default function Search() {
  const { spotify, deemixARL, spotifyOK, deemixOK, prefs } = useCreds()
  const jobs = useJobs()
  const [tab, setTab] = useState<Tab>('spotify')
  const [q, setQ] = useState('')
  const [tracks, setTracks] = useState<Track[]>([])
  const [busy, setBusy] = useState(false)
  const [searchErr, setSearchErr] = useState<string>('')
  const [playlistEnqueueing, setPlaylistEnqueueing] = useState(false)

  const accent = tab === 'spotify' ? 'spotify' : 'deezer'
  const accentBar = tab === 'spotify' ? 'bg-spotify' : 'bg-deezer'

  // Default format/bitrate for playlist enqueue (from preferences).
  function defaultOpts(service: Tab) {
    if (service === 'spotify') {
      return { format: prefs.spotifyFormat, bitrate: prefs.spotifyBitrate, realtime: prefs.realtimeSpotify }
    }
    return { format: prefs.deemixFormat, bitrate: undefined as number | undefined, realtime: prefs.realtimeDeemix }
  }

  async function run() {
    if (!q.trim()) return

    // If user pasted a playlist/album URL, enqueue everything via /playlist.
    const urlKind = detectURLKind(q)
    if (urlKind && (urlKind.kind === 'playlist' || urlKind.kind === 'album')) {
      setPlaylistEnqueueing(true)
      setSearchErr('')
      try {
        const baseOpts = defaultOpts(urlKind.service)
        const opts = { url: q.trim(), format: baseOpts.format, bitrate: baseOpts.bitrate, lyrics: prefs.lyrics, realtime: baseOpts.realtime }
        if (urlKind.service === 'spotify') {
          if (!spotify) throw new Error('Spotify not configured')
          const r = await startSpotifyPlaylist(spotify, opts)
          r.jobs.forEach((j) => jobs.add(
            { job_id: j.job_id, events_url: j.events_url, file_url: j.file_url, status_url: j.status_url, status: 'queued' },
            'spotify',
            { title: j.title },
          ))
          toast.success(`Queued ${r.jobs.length} tracks from "${r.playlist.name}"`)
        } else {
          if (!deemixARL) throw new Error('Deezer ARL not set')
          const r = await startDeemixPlaylist(deemixARL, opts)
          r.jobs.forEach((j) => jobs.add(
            { job_id: j.job_id, events_url: j.events_url, file_url: j.file_url, status_url: j.status_url, status: 'queued' },
            'deemix',
            { title: j.title },
          ))
          toast.success(`Queued ${r.jobs.length} tracks from "${r.playlist.name}"`)
        }
        setQ('')
      } catch (e) {
        const msg = (e as Error).message ?? String(e)
        setSearchErr(msg)
        toast.error(msg)
      } finally {
        setPlaylistEnqueueing(false)
      }
      return
    }

    // Otherwise free-text search.
    setBusy(true)
    setSearchErr('')
    try {
      if (tab === 'spotify') {
        if (!spotify) throw new Error('Spotify not configured')
        const r = await searchSpotify(spotify, q.trim())
        setTracks(parseSpotify(r))
      } else {
        if (!deemixARL) throw new Error('Deezer ARL not set')
        const r = await searchDeemix(deemixARL, q.trim())
        setTracks(parseDeezer(r))
      }
    } catch (e) {
      const msg = (e as Error).message ?? String(e)
      setSearchErr(msg)
      toast.error(msg)
    } finally {
      setBusy(false)
    }
  }

  async function enqueueTrack(t: Track, fmt: string, bitrate?: number) {
    const opts = {
      url: t.url, format: fmt, bitrate,
      lyrics: prefs.lyrics,
      realtime: tab === 'spotify' ? prefs.realtimeSpotify : prefs.realtimeDeemix,
    }
    try {
      if (tab === 'spotify') {
        if (!spotify) throw new Error('Spotify not configured')
        const ack = await startSpotifyDownload(spotify, opts)
        jobs.add(ack, 'spotify', { title: t.title, artist: t.artist, album: t.album, format: fmt })
      } else {
        if (!deemixARL) throw new Error('Deezer ARL not set')
        const ack = await startDeemixDownload(deemixARL, opts)
        jobs.add(ack, 'deemix', { title: t.title, artist: t.artist, album: t.album, format: fmt })
      }
      toast.success('queued ' + t.title)
    } catch (e) {
      toast.error((e as Error).message ?? String(e))
    }
  }

  const tabOK = tab === 'spotify' ? spotifyOK : deemixOK

  return (
    <div className="space-y-4">
      <div className="flex items-center gap-1 border-b border-white/10">
        <TabButton active={tab === 'spotify'} accent="bg-spotify" onClick={() => setTab('spotify')}>Spotify</TabButton>
        <TabButton active={tab === 'deezer'}  accent="bg-deezer"  onClick={() => setTab('deezer')}>Deezer</TabButton>
        <div className="ml-auto text-xs">
          {!tabOK && <Link to="/settings" className="text-red-400 hover:underline">
            {tab === 'spotify' ? 'Connect Spotify →' : 'Add Deezer ARL →'}
          </Link>}
        </div>
      </div>

      <div className="flex gap-2">
        <input
          className="flex-1 rounded-md bg-white/5 border border-white/10 px-3 py-2 text-sm"
          placeholder={tab === 'spotify'
            ? 'Search Spotify or paste a playlist/album URL…'
            : 'Search Deezer or paste a playlist/album URL…'}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter') run() }}
          disabled={!tabOK}
        />
        <button
          className={clsx('px-4 py-2 rounded-md text-sm font-medium', accentBar, tab === 'spotify' ? 'text-black' : 'text-white', !tabOK && 'opacity-50')}
          onClick={run}
          disabled={busy || playlistEnqueueing || !tabOK}
        >
          {playlistEnqueueing ? 'Queuing…' : busy ? '…' : 'Search'}
        </button>
      </div>

      {detectURLKind(q)?.kind === 'playlist' && (
        <p className="text-xs text-white/60">Playlist URL detected — Enter to enqueue every track with your default format settings.</p>
      )}
      {detectURLKind(q)?.kind === 'album' && (
        <p className="text-xs text-white/60">Album URL detected — Enter to enqueue every track with your default format settings.</p>
      )}

      {searchErr && (
        <div className="rounded-md border border-red-500/40 bg-red-500/10 p-3 text-sm text-red-200">
          <div className="font-semibold mb-1">Failed</div>
          <div className="whitespace-pre-wrap wrap-break-word">{searchErr}</div>
        </div>
      )}

      <ul className="space-y-2">
        {tracks.map((t) => (
          <li key={t.id} className={clsx('flex items-center gap-3 rounded-md border border-white/10 p-3', 'hover:bg-white/5')}>
            <img src={t.cover} alt="" className="w-12 h-12 rounded-sm object-cover bg-white/10" loading="lazy" />
            <div className="flex-1 min-w-0">
              <div className="truncate text-sm font-medium">{t.title}</div>
              <div className="truncate text-xs text-white/60">{t.artist} · {t.album}</div>
            </div>
            <FormatPicker accent={accent} onPick={(fmt, bitrate) => enqueueTrack(t, fmt, bitrate)} />
          </li>
        ))}
      </ul>
    </div>
  )
}

function TabButton({ active, accent, onClick, children }: { active: boolean; accent: string; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      onClick={onClick}
      className={clsx('px-4 py-2 text-sm relative', active ? 'text-white' : 'text-white/60 hover:text-white')}
    >
      {children}
      <span className={clsx('absolute left-0 right-0 -bottom-px h-0.5', active ? accent : 'bg-transparent')} />
    </button>
  )
}

function FormatPicker({ accent, onPick }: { accent: 'spotify' | 'deezer'; onPick: (fmt: string, bitrate?: number) => void }) {
  const [open, setOpen] = useState(false)
  const opts = accent === 'spotify'
    ? [
        { label: 'Vorbis 96',  fmt: 'ogg', bitrate: 96 },
        { label: 'Vorbis 160', fmt: 'ogg', bitrate: 160 },
        { label: 'Vorbis 320', fmt: 'ogg', bitrate: 320 },
        { label: 'MP3 320',    fmt: 'mp3', bitrate: 320 },
        { label: 'FLAC (Platinum only)', fmt: 'flac' },
      ]
    : [
        { label: 'FLAC',     fmt: 'FLAC' },
        { label: 'MP3 320',  fmt: 'MP3_320' },
        { label: 'MP3 128',  fmt: 'MP3_128' },
      ]
  const bar = accent === 'spotify' ? 'bg-spotify text-black' : 'bg-deezer text-white'
  return (
    <div className="relative">
      <button
        onClick={() => setOpen((v) => !v)}
        className={clsx('px-3 py-1.5 rounded-md text-xs font-medium', bar)}
      >Download ▾</button>
      {open && (
        <div className="absolute right-0 mt-1 z-10 min-w-[160px] rounded-md border border-white/10 bg-zinc-900 shadow-lg">
          {opts.map((o) => (
            <button
              key={o.label}
              className="w-full text-left px-3 py-1.5 text-xs hover:bg-white/10"
              onClick={() => { setOpen(false); onPick(o.fmt, o.bitrate) }}
            >{o.label}</button>
          ))}
        </div>
      )}
    </div>
  )
}

// --- response parsers ---

function parseSpotify(raw: unknown): Track[] {
  const r = raw as { tracks?: { items?: SpotifyAPITrack[] } }
  const items = r?.tracks?.items ?? []
  return items.map((t) => ({
    id: t.id,
    title: t.name,
    artist: (t.artists ?? []).map((a) => a.name).join(', '),
    album: t.album?.name ?? '',
    cover: t.album?.images?.[0]?.url ?? '',
    url: `https://open.spotify.com/track/${t.id}`,
    duration: t.duration_ms ? Math.round(t.duration_ms / 1000) : undefined,
  }))
}

function parseDeezer(raw: unknown): Track[] {
  const r = raw as { data?: DeezerAPITrack[] }
  const items = r?.data ?? []
  return items.map((t) => ({
    id: String(t.id),
    title: t.title,
    artist: t.artist?.name ?? '',
    album: t.album?.title ?? '',
    cover: t.album?.cover_medium ?? '',
    url: t.link ?? `https://www.deezer.com/track/${t.id}`,
    duration: t.duration,
  }))
}

type SpotifyAPITrack = {
  id: string
  name: string
  duration_ms?: number
  artists?: { name: string }[]
  album?: { name?: string; images?: { url: string }[] }
}

type DeezerAPITrack = {
  id: number | string
  title: string
  link?: string
  duration?: number
  artist?: { name?: string }
  album?: { title?: string; cover_medium?: string }
}
