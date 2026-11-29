import { useEffect, useState } from 'react'

// All credentials live in browser localStorage. No server-side store.
// Same trust model as the CLI's on-disk credentials.json.

export type SpotifyCreds = {
  username: string
  data_b64: string  // base64 of librespot StoredCredentials.Data
  device_id: string // 40-char hex
  client_id?: string // OPTIONAL: user's Spotify Developer App client id.
                     // If absent, server falls back to the librespot session
                     // token (works, but globally rate-limited).
}

const KEY_SPOTIFY = 'laya.spotify_creds'
const KEY_DEEMIX_ARL = 'laya.deemix_arl'
const KEY_PREFS = 'laya.prefs'

export type Prefs = {
  spotifyFormat: 'ogg' | 'mp3' | 'm4a' | 'opus' | 'flac'
  spotifyBitrate: 96 | 160 | 320
  deemixFormat: 'FLAC' | 'MP3_320' | 'MP3_128' | 'MP3_64'
  realtimeSpotify: boolean
  realtimeDeemix: boolean
  lyrics: boolean
}

export const defaultPrefs: Prefs = {
  spotifyFormat: 'ogg',
  spotifyBitrate: 320,
  deemixFormat: 'FLAC',
  realtimeSpotify: true,
  realtimeDeemix: false,
  lyrics: true,
}

export function loadSpotifyCreds(): SpotifyCreds | null {
  try {
    const v = localStorage.getItem(KEY_SPOTIFY)
    return v ? JSON.parse(v) : null
  } catch { return null }
}

export function saveSpotifyCreds(c: SpotifyCreds | null) {
  if (c) localStorage.setItem(KEY_SPOTIFY, JSON.stringify(c))
  else localStorage.removeItem(KEY_SPOTIFY)
  window.dispatchEvent(new Event('creds:changed'))
}

export function loadDeemixARL(): string {
  return localStorage.getItem(KEY_DEEMIX_ARL) ?? ''
}

export function saveDeemixARL(arl: string) {
  if (arl) localStorage.setItem(KEY_DEEMIX_ARL, arl)
  else localStorage.removeItem(KEY_DEEMIX_ARL)
  window.dispatchEvent(new Event('creds:changed'))
}

export function loadPrefs(): Prefs {
  try {
    const v = localStorage.getItem(KEY_PREFS)
    if (!v) return defaultPrefs
    return { ...defaultPrefs, ...JSON.parse(v) }
  } catch { return defaultPrefs }
}

export function savePrefs(p: Prefs) {
  localStorage.setItem(KEY_PREFS, JSON.stringify(p))
  window.dispatchEvent(new Event('creds:changed'))
}

export function useCreds() {
  const [snap, setSnap] = useState(() => snapshot())
  useEffect(() => {
    const on = () => setSnap(snapshot())
    window.addEventListener('creds:changed', on)
    window.addEventListener('storage', on)
    return () => {
      window.removeEventListener('creds:changed', on)
      window.removeEventListener('storage', on)
    }
  }, [])
  return snap
}

function snapshot() {
  const spotify = loadSpotifyCreds()
  const deemixARL = loadDeemixARL()
  return {
    spotify,
    deemixARL,
    spotifyOK: !!spotify?.data_b64 && !!spotify?.username && !!spotify?.device_id,
    deemixOK: !!deemixARL,
    prefs: loadPrefs(),
  }
}
