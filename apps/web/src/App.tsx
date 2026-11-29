import { NavLink, Outlet } from 'react-router-dom'
import { useCreds } from './lib/creds'
import { JobsProvider, useJobs } from './lib/jobs'
import type { JobSnapshot } from './lib/api'
import clsx from 'clsx'

export default function App() {
  return (
    <JobsProvider>
      <Layout />
    </JobsProvider>
  )
}

function Layout() {
  const { spotifyOK, deemixOK } = useCreds()
  return (
    <div className="min-h-full flex flex-col">
      <header className="border-b border-white/10 px-6 py-3 flex items-center gap-6">
        <span className="font-semibold tracking-tight">Laya</span>
        <nav className="flex gap-4 text-sm">
          <NavLink to="/" className={({ isActive }) => clsx('hover:text-white', isActive ? 'text-white' : 'text-white/60')}>
            Search
          </NavLink>
          <NavLink to="/settings" className={({ isActive }) => clsx('hover:text-white', isActive ? 'text-white' : 'text-white/60')}>
            Settings
          </NavLink>
        </nav>
        <div className="ml-auto flex items-center gap-3 text-xs">
          <Indicator color="bg-spotify" ok={spotifyOK} label="Spotify" />
          <Indicator color="bg-deezer"  ok={deemixOK}  label="Deezer" />
        </div>
      </header>
      <div className="flex-1 grid grid-cols-1 lg:grid-cols-[1fr_360px] min-h-0">
        <main className="px-6 py-6 max-w-4xl mx-auto w-full overflow-y-auto">
          <Outlet />
        </main>
        <aside className="border-l border-white/10 bg-zinc-950/60 overflow-y-auto">
          <DownloadSidebar />
        </aside>
      </div>
    </div>
  )
}

function Indicator({ ok, color, label }: { ok: boolean; color: string; label: string }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <span className={clsx('w-2 h-2 rounded-full', ok ? color : 'bg-red-500')} />
      <span className={ok ? 'text-white/80' : 'text-red-400'}>{label}{ok ? '' : ' off'}</span>
    </span>
  )
}

function DownloadSidebar() {
  const { jobs, cancel, remove, clearFinished } = useJobs()

  const active = jobs.filter((j) => j.status === 'queued' || j.status === 'running')
  const finished = jobs.filter((j) => j.status === 'done' || j.status === 'error' || j.status === 'canceled')
    .sort((a, b) => (b.completed_at ?? '').localeCompare(a.completed_at ?? ''))

  return (
    <div className="p-4 space-y-3">
      <div className="flex items-center justify-between">
        <h2 className="text-sm font-medium">Downloads</h2>
        <div className="flex items-center gap-3 text-xs text-white/50">
          <span>{active.length} active</span>
          {finished.length > 0 && (
            <button className="hover:text-white" onClick={clearFinished}>clear</button>
          )}
        </div>
      </div>
      {jobs.length === 0 && (
        <div className="text-xs text-white/40 py-4">No downloads yet. Pick tracks from Search.</div>
      )}
      {active.map((j) => (
        <JobCard key={j.id} job={j} onCancel={() => cancel(j.id)} />
      ))}
      {finished.length > 0 && (
        <div className="pt-3 border-t border-white/10 space-y-2">
          {finished.map((j) => (
            <JobCard key={j.id} job={j} onDismiss={() => remove(j.id)} />
          ))}
        </div>
      )}
    </div>
  )
}

function JobCard({ job, onCancel, onDismiss }: { job: JobSnapshot; onCancel?: () => void; onDismiss?: () => void }) {
  const svc = job.service
  const accent = svc === 'spotify' ? 'bg-spotify text-black' : 'bg-deezer text-white'
  const barColor = svc === 'spotify' ? 'bg-spotify' : 'bg-deezer'
  const pct = job.progress.percent < 0 ? null : Math.round(job.progress.percent * 100)
  const isActive = job.status === 'queued' || job.status === 'running'
  const isError = job.status === 'error' || job.status === 'canceled'

  const stageLabel =
    job.status === 'queued' ? 'queued…' :
    job.status === 'done'   ? 'saved' :
    job.status === 'canceled' ? 'canceled' :
    job.status === 'error' ? 'failed' :
    job.progress.stage === 'stream'   ? (pct == null ? 'streaming…' : `${pct}%`) :
    job.progress.stage === 'encode'   ? 'encoding…' :
    job.progress.stage === 'metadata' ? 'fetching info…' :
    job.progress.stage

  return (
    <div className={clsx('rounded-md border p-2 text-xs',
      isError ? 'border-red-500/30 bg-red-500/10' : 'border-white/10 bg-white/2')}>
      <div className="flex items-start gap-2">
        <span className={clsx('shrink-0 rounded-sm px-1.5 py-0.5 text-[10px] font-bold uppercase', accent)}>
          {svc === 'spotify' ? 'spotify' : 'deezer'}
        </span>
        <div className="flex-1 min-w-0">
          <div className="truncate font-medium">{job.title ?? job.url ?? job.id.slice(0, 8)}</div>
          <div className="truncate text-white/50">
            {job.artist ?? ''}{job.album ? ` · ${job.album}` : ''}
          </div>
        </div>
        {isActive && onCancel && (
          <button className="text-white/40 hover:text-red-400" title="Cancel" onClick={onCancel}>✕</button>
        )}
        {!isActive && onDismiss && (
          <button className="text-white/40 hover:text-white" title="Dismiss" onClick={onDismiss}>✕</button>
        )}
      </div>
      <div className="mt-1.5 flex justify-between text-[10px] text-white/50">
        <span>{stageLabel}</span>
        {job.format && <span className="uppercase">{job.format}</span>}
      </div>
      <div className="mt-1 h-1 rounded-full bg-white/10 overflow-hidden">
        <div
          className={clsx('h-full transition-all',
            isError ? 'bg-red-500/60' : (job.status === 'done' ? barColor : barColor + ' opacity-80'))}
          style={{ width: (job.status === 'done' ? 100 : (pct ?? (isActive ? 5 : 0))) + '%' }}
        />
      </div>
      {isError && job.error && (
        <div className="mt-1.5 text-[11px] text-red-200 whitespace-pre-wrap wrap-break-word">
          {job.error.message}
        </div>
      )}
    </div>
  )
}
