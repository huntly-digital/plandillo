import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, fmtStamp, type Launch } from './api'
import { Icon } from './icons'
import { tr } from './i18n'
import { workspacePath } from './workspacePath'

const BTN = 'inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-md border border-ln bg-sf px-2.5 text-[13px] font-medium text-tx no-underline hover:bg-sk disabled:cursor-default disabled:opacity-50'
const OPEN = new Set<Launch['state']>(['queued', 'claimed', 'running'])

/** The prefilled message of "Open in Codex", which the user checks and sends. It carries the card link, never a token.
 *  The runner never uses it: "Run in Codex" sends the board's own template (LaunchPrompt in internal/service/launches.go). */
export function codexPrompt(code: string) {
  return tr('Возьми в работу задачу {code} из Plandillo ({url}). Прочитай именно её через Plandillo MCP: get_task с id {code}. Работай по skill plandillo и, начиная работу, переведи задачу в активный статус через move_tasks (обычно doing).',
    { code, url: location.origin + workspacePath('/t/' + code) })
}

function launchLabel(l: Launch) {
  switch (l.state) {
    case 'queued': return tr('В очереди: ждёт компьютер с plandillo-cli runner')
    case 'claimed': return tr('{runner} запускает Codex', { runner: l.runner })
    case 'running': return tr('Codex работает на {runner}', { runner: l.runner })
    case 'done': return tr('Codex закончил первый ход')
    case 'failed': return tr('Не удалось: {error}', { error: l.error })
    case 'cancelled': return tr('Запуск отменён')
    case 'expired': return tr('Компьютер не взял запуск за 15 минут')
  }
}

/** "Run in Codex": queues the task for the owner's runner (also from a phone) and shows how far it got. */
export function CodexLaunch({ code }: { code: string }) {
  const qc = useQueryClient()
  // Expiry happens on the server's clock without an event, so an open launch is re-read now and then.
  const q = useQuery({ queryKey: ['launch', code], queryFn: () => api.taskLaunch(code), refetchInterval: (query) => OPEN.has(query.state.data?.state as Launch['state']) ? 30_000 : false })
  const [err, setErr] = useState('')
  const refresh = () => qc.invalidateQueries({ queryKey: ['launch', code] })
  const queue = useMutation({ mutationFn: () => api.queueLaunch(code), onMutate: () => setErr(''), onSuccess: refresh, onError: (e: Error) => setErr(e.message) })
  const cancel = useMutation({ mutationFn: () => api.cancelLaunch(code), onMutate: () => setErr(''), onSettled: refresh, onError: (e: Error) => setErr(e.message) })
  const l = q.data
  const desktop = !matchMedia('(pointer: coarse)').matches // codex:// links need the Codex app on this computer
  return (
    <div className="flex flex-wrap items-center gap-2 border-b border-ln px-4 py-2 text-[13px]">
      <button type="button" className={BTN} disabled={queue.isPending || (!!l && OPEN.has(l.state))} onClick={() => queue.mutate()}
        title={tr('Компьютер с plandillo-cli runner начнёт чат Codex в папке репозитория и отправит задачу.')}>
        <Icon name="spark" size={15} sw={1.8} />{tr('Запустить в Codex')}
      </button>
      {l && <span className="min-w-0 break-words text-t2" role="status">{launchLabel(l)}</span>}
      {l?.state === 'queued' && <button type="button" className={BTN} disabled={cancel.isPending} onClick={() => cancel.mutate()}>{tr('Отменить')}</button>}
      {l?.thread_id && desktop && <a className={BTN} href={'codex://threads/' + encodeURIComponent(l.thread_id)}>{tr('Открыть чат')}</a>}
      {err && <span role="alert" className="text-rd">{err}</span>}
    </div>
  )
}

/** Settings of the runner: the token it claims launches with and the runner.json to put on the computer. */
export function CodexRunner() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['runner-token'], queryFn: api.runnerStatus })
  const [token, setToken] = useState('')
  const [err, setErr] = useState('')
  const [copied, setCopied] = useState(false)
  const refresh = () => qc.invalidateQueries({ queryKey: ['runner-token'] })
  const create = useMutation({ mutationFn: api.createRunnerToken, onSuccess: (r) => { setToken(r.token); setErr(''); refresh() }, onError: (e: Error) => setErr(e.message) })
  const revoke = useMutation({ mutationFn: api.revokeRunnerToken, onSuccess: () => { setToken(''); setErr(''); refresh() }, onError: (e: Error) => setErr(e.message) })
  const s = q.data
  const config = JSON.stringify({ url: location.origin, token: token || 'plr_…', repos: { 'https://github.com/owner/name': '/Users/you/code/name' } }, null, 2)
  const copy = () => navigator.clipboard?.writeText(config).then(() => { setCopied(true); setTimeout(() => setCopied(false), 1500) }, (e: Error) => setErr(e.message))
  return (
    <details className="group border-t border-ln px-4 py-2.5 text-[13px]">
      <summary className="flex cursor-pointer list-none items-center justify-between gap-2 font-medium [&::-webkit-details-marker]:hidden">
        {tr('Запуск в Codex с компьютера')}<span className="text-t3 motion-safe:transition-transform group-open:rotate-180"><Icon name="chevron" size={15} /></span>
      </summary>
      <div className="grid gap-2.5 pt-3">
        <p className="text-t2">{tr('Кнопка «Запустить в Codex» в задаче ставит её в очередь, а plandillo-cli runner на вашем компьютере начинает чат Codex в папке репозитория и отправляет задачу. Компьютер сам спрашивает доску, доска к нему не подключается.')}</p>
        <p className="text-t2" role="status">{!s?.configured ? tr('Токен раннера не создан')
          : s.seen_at ? tr('Раннер был на связи: {time}', { time: fmtStamp(s.seen_at) }) : tr('Токен создан, раннер ещё не подключался')}</p>
        <div className="flex flex-wrap gap-2">
          <button type="button" className={BTN} disabled={create.isPending} onClick={() => create.mutate()}>{s?.configured ? tr('Заменить токен') : tr('Создать токен')}</button>
          {s?.configured && <button type="button" className={BTN} disabled={revoke.isPending} onClick={() => revoke.mutate()}>{tr('Отозвать токен')}</button>}
        </div>
        {token && <p className="font-medium">{tr('Токен показан один раз: сохраните runner.json сейчас.')}</p>}
        <div className="relative min-w-0 rounded-lg border border-ln bg-sf2">
          <pre className="whitespace-pre-wrap [overflow-wrap:anywhere] py-2.5 pr-12 pl-3 font-mono text-xs leading-relaxed" dir="ltr">{config}</pre>
          <button type="button" className="absolute top-1.5 right-1.5 grid size-8 place-items-center rounded-md border border-ink bg-ink text-inkt hover:opacity-90"
            aria-label={tr('Скопировать runner.json')} title={tr('Скопировать runner.json')} onClick={copy}>
            <Icon name={copied ? 'check' : 'doc'} size={14} />
          </button>
        </div>
        <p className="text-t3">{tr('Сохраните файл как runner.json рядом с cli.json от plandillo-cli (macOS: ~/Library/Application Support/plandillo/, Linux: ~/.config/plandillo/), укажите в repos адрес репозитория из настроек проекта и путь к его папке, затем запустите plandillo-cli runner.')}</p>
        {err && <p role="alert" className="text-rd">{err}</p>}
      </div>
    </details>
  )
}
