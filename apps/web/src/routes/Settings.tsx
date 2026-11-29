import { useState } from 'react'
import { toast } from 'sonner'
import {
  loadDeemixARL, saveDeemixARL,
  loadSpotifyCreds, saveSpotifyCreds, useCreds,
  loadPrefs, savePrefs,
  type Prefs, type SpotifyCreds,
} from '../lib/creds'

export default function Settings() {
  const { spotifyOK, deemixOK } = useCreds()
  const [arl, setArl] = useState(loadDeemixARL())
  const [spotJSON, setSpotJSON] = useState('')
  const [clientId, setClientId] = useState(loadSpotifyCreds()?.client_id ?? '')
  const [prefs, setPrefs] = useState<Prefs>(loadPrefs())

  return (
    <div className="space-y-8 max-w-2xl">
      <Section title="Spotify" accent="spotify" ok={spotifyOK}>
        <p className="text-sm text-white/70">
          Paste the contents of <code>~/.config/laya/credentials.json</code> below.
          That file is generated the first time you run <code>zotify</code> locally and
          carries a refreshable OAuth blob (no password).
        </p>
        <textarea
          className="w-full h-36 rounded-md bg-white/5 border border-white/10 p-3 text-sm font-mono"
          placeholder='{"username":"...","data":"BASE64...","device_id":"40hex..."}'
          value={spotJSON}
          onChange={(e) => setSpotJSON(e.target.value)}
        />
        <details className="text-xs text-white/60">
          <summary className="cursor-pointer">Optional: Spotify Developer Client ID</summary>
          <p className="mt-2">
            Provide your own Spotify Developer App client id to get a private Web API
            quota. Without it the server falls back to a shared token that may be
            rate-limited under load. Create one at{' '}
            <a className="underline" href="https://developer.spotify.com/dashboard" target="_blank" rel="noreferrer">developer.spotify.com</a>.
          </p>
          <input
            className="w-full mt-2 rounded-md bg-white/5 border border-white/10 p-2 text-sm font-mono"
            placeholder="32-char hex client id (optional)"
            value={clientId}
            onChange={(e) => setClientId(e.target.value)}
          />
        </details>
        <div className="flex gap-2">
          <button
            className="px-4 py-2 rounded-md bg-spotify text-black text-sm font-medium"
            onClick={() => {
              const existing = loadSpotifyCreds()
              const cidTrim = clientId.trim()
              // Allow saving client_id alone if creds already stored.
              if (!spotJSON.trim() && existing) {
                saveSpotifyCreds({ ...existing, client_id: cidTrim || undefined })
                toast.success(cidTrim ? 'Client ID saved' : 'Client ID cleared')
                return
              }
              try {
                const c = JSON.parse(spotJSON) as SpotifyCreds & { data?: string }
                const data_b64 = c.data_b64 ?? c.data ?? ''
                const missing: string[] = []
                if (!c.username) missing.push('username')
                if (!data_b64) missing.push('data')
                if (!c.device_id) missing.push('device_id')
                if (missing.length) {
                  toast.error('JSON missing: ' + missing.join(', '))
                  return
                }
                saveSpotifyCreds({
                  username: c.username,
                  data_b64,
                  device_id: c.device_id,
                  client_id: cidTrim || c.client_id || undefined,
                })
                setSpotJSON('')
                toast.success('Spotify creds saved (browser only)')
              } catch (e) { toast.error(String(e)) }
            }}
          >Save</button>
          <button
            className="px-4 py-2 rounded-md bg-white/10 text-sm"
            onClick={() => { saveSpotifyCreds(null); setClientId(''); toast('Spotify creds cleared') }}
          >Clear</button>
        </div>
        {spotifyOK && (
          <div className="text-xs text-white/60">
            Stored as: {loadSpotifyCreds()?.username} (device {loadSpotifyCreds()?.device_id?.slice(0,8)}…)
            {loadSpotifyCreds()?.client_id ? ' · custom client_id' : ' · using shared session token'}
          </div>
        )}
      </Section>

      <Section title="Deezer" accent="deezer" ok={deemixOK}>
        <p className="text-sm text-white/70">
          Paste your ARL cookie from your browser:
          DevTools → Application → Cookies → www.deezer.com → <code>arl</code>. It's a 192-char hex string.
        </p>
        <input
          className="w-full rounded-md bg-white/5 border border-white/10 p-3 text-sm font-mono"
          placeholder="abcdef0123…"
          value={arl}
          onChange={(e) => setArl(e.target.value)}
        />
        <div className="flex gap-2">
          <button
            className="px-4 py-2 rounded-md bg-deezer text-white text-sm font-medium"
            onClick={() => { saveDeemixARL(arl.trim()); toast.success('Deezer ARL saved (browser only)') }}
          >Save</button>
          <button
            className="px-4 py-2 rounded-md bg-white/10 text-sm"
            onClick={() => { setArl(''); saveDeemixARL(''); toast('ARL cleared') }}
          >Clear</button>
        </div>
      </Section>

      <Section title="Download preferences" accent={null} ok={true}>
        <Row label="Spotify format">
          <select
            className="rounded-md bg-white/5 border border-white/10 px-2 py-1 text-sm"
            value={prefs.spotifyFormat}
            onChange={(e) => commit({ ...prefs, spotifyFormat: e.target.value as Prefs['spotifyFormat'] })}
          >
            {(['ogg','mp3','m4a','opus','flac'] as const).map(v => <option key={v} value={v}>{v}</option>)}
          </select>
        </Row>
        <Row label="Spotify bitrate (kbps)">
          <select
            className="rounded-md bg-white/5 border border-white/10 px-2 py-1 text-sm"
            value={prefs.spotifyBitrate}
            onChange={(e) => commit({ ...prefs, spotifyBitrate: Number(e.target.value) as Prefs['spotifyBitrate'] })}
          >
            {[96, 160, 320].map(v => <option key={v} value={v}>{v}</option>)}
          </select>
        </Row>
        <Row label="Deezer format">
          <select
            className="rounded-md bg-white/5 border border-white/10 px-2 py-1 text-sm"
            value={prefs.deemixFormat}
            onChange={(e) => commit({ ...prefs, deemixFormat: e.target.value as Prefs['deemixFormat'] })}
          >
            {(['FLAC','MP3_320','MP3_128','MP3_64'] as const).map(v => <option key={v} value={v}>{v}</option>)}
          </select>
        </Row>
        <Row label="Real-time mode (Spotify)">
          <Toggle checked={prefs.realtimeSpotify} onChange={(v) => commit({ ...prefs, realtimeSpotify: v })} />
        </Row>
        <Row label="Real-time mode (Deezer)">
          <Toggle checked={prefs.realtimeDeemix} onChange={(v) => commit({ ...prefs, realtimeDeemix: v })} />
        </Row>
        <Row label="Save lyrics (.lrc)">
          <Toggle checked={prefs.lyrics} onChange={(v) => commit({ ...prefs, lyrics: v })} />
        </Row>
      </Section>
    </div>
  )

  function commit(p: Prefs) { setPrefs(p); savePrefs(p) }
}

function Section({ title, accent, ok, children }: { title: string; accent: 'spotify' | 'deezer' | null; ok: boolean; children: React.ReactNode }) {
  const bar = accent === 'spotify' ? 'bg-spotify' : accent === 'deezer' ? 'bg-deezer' : 'bg-white/20'
  return (
    <section className="rounded-lg border border-white/10 overflow-hidden">
      <div className="flex items-center gap-3 px-4 py-3 border-b border-white/10">
        <span className={`w-1.5 h-5 rounded-sm ${bar}`} />
        <h2 className="font-medium">{title}</h2>
        {accent !== null && (
          <span className={`ml-auto text-xs ${ok ? 'text-white/70' : 'text-red-400'}`}>
            {ok ? 'configured' : 'not configured'}
          </span>
        )}
      </div>
      <div className="p-4 space-y-3">{children}</div>
    </section>
  )
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-center justify-between text-sm">
      <span className="text-white/80">{label}</span>
      {children}
    </div>
  )
}

function Toggle({ checked, onChange }: { checked: boolean; onChange: (v: boolean) => void }) {
  return (
    <button
      role="switch"
      aria-checked={checked}
      onClick={() => onChange(!checked)}
      className={`relative w-10 h-5 rounded-full transition ${checked ? 'bg-emerald-500' : 'bg-white/10'}`}
    >
      <span className={`absolute top-0.5 left-0.5 w-4 h-4 bg-white rounded-full transition ${checked ? 'translate-x-5' : ''}`} />
    </button>
  )
}
