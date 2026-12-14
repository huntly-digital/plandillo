import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errText, errorKind } from './api'
import { locale, tr } from './i18n'
import { Icon } from './icons'
import { PlandilloLogo } from './PlandilloLogo'
import { ErrorPage, Select, btn, btnPri, cap } from './ui'
import { workspaceSlug } from './workspacePath'

export function OAuthConsent() {
  const request = useQuery({ queryKey: ['oauth-request', location.search], queryFn: () => api.oauthRequest(location.search), retry: false })
  const spaces = useQuery({ queryKey: ['workspaces'], queryFn: api.spaces })
  const [selected, setSelected] = useState('')
  const [write, setWrite] = useState(true)
  const active = spaces.data?.filter(s => !s.archived_at) ?? []
  const workspace = selected || String(active[0]?.id ?? '')
  const decision = useMutation({
    mutationFn: (allow: boolean) => api.oauthDecision(location.search, Number(workspace), allow, !!request.data?.write && write),
    onSuccess: result => location.replace(result.redirect),
    gcTime: 0,
  })
  const error = request.error || spaces.error || decision.error
  // A broken or stale link: nothing to approve, so explain it on a full page instead of a red line in an empty card.
  if (request.error && errorKind(request.error) === 'other') return <ErrorPage full kind="other" error={request.error}
    title={tr('Ссылка для подключения не работает')}
    hint={tr('Она устарела или открылась не полностью. Начните подключение заново в приложении, которое просит доступ.')}
    actions={<a className={btn} href="/">{tr('На главную')}</a>} />
  if (request.error) return <ErrorPage full error={request.error} />
  return <main className="min-h-screen grid place-items-center bg-bg p-4 text-tx">
    <section className="grid w-full max-w-md gap-4 rounded-lg border border-ln bg-sf p-6 shadow-pop">
      <PlandilloLogo />
      <h1 className="text-xl font-semibold">{tr('Подключение к Plandillo')}</h1>
      {request.data && <>
        <p className="break-words">{tr('Приложение «{name}» запрашивает доступ к задачам и страницам.', { name: request.data.client })}</p>
        <p className="min-w-0 break-all text-xs text-t2">{tr('Адрес возврата')} <code>{request.data.redirect_uri}</code></p>
        <div className="grid gap-1"><span className={cap}>{tr('Рабочее пространство')}</span>
          <Select block label={tr('Рабочее пространство')} value={workspace} onChange={setSelected} options={active.map(s => ({ value: String(s.id), label: s.name }))} />
        </div>
        {request.data.write ? <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={write} onChange={e => setWrite(e.target.checked)} />{tr('Разрешить изменения в этом пространстве')}
        </label> : <p>{tr('Только чтение')}</p>}
        <div className="flex flex-wrap justify-end gap-2">
          <button className={btn} disabled={decision.isPending} onClick={() => decision.mutate(false)}>{tr('Отмена')}</button>
          <button className={btnPri} disabled={!workspace || decision.isPending} onClick={() => decision.mutate(true)}>{tr('Разрешить')}</button>
        </div>
      </>}
      {request.isPending && <p role="status">{tr('Загрузка…')}</p>}
      {error && <p role="alert" className="text-sm text-rd">{errText(error)}</p>}
    </section>
  </main>
}

// Brand marks from lobe-icons (MIT), inlined so the UI contacts no outside host.
const CLAUDE = 'M4.709 15.955l4.72-2.647.08-.23-.08-.128H9.2l-.79-.048-2.698-.073-2.339-.097-2.266-.122-.571-.121L0 11.784l.055-.352.48-.321.686.06 1.52.103 2.278.158 1.652.097 2.449.255h.389l.055-.157-.134-.098-.103-.097-2.358-1.596-2.552-1.688-1.336-.972-.724-.491-.364-.462-.158-1.008.656-.722.881.06.225.061.893.686 1.908 1.476 2.491 1.833.365.304.145-.103.019-.073-.164-.274-1.355-2.446-1.446-2.49-.644-1.032-.17-.619a2.970 2.970 0 01-.104-.729L6.283.134 6.696 0l.996.134.42.364.62 1.414 1.002 2.229 1.555 3.03.456.898.243.832.091.255h.158V9.01l.128-1.706.237-2.095.23-2.695.08-.76.376-.91.747-.492.584.28.48.685-.067.444-.286 1.851-.559 2.903-.364 1.942h.212l.243-.242.985-1.306 1.652-2.064.73-.82.85-.904.547-.431h1.033l.76 1.129-.34 1.166-1.064 1.347-.881 1.142-1.264 1.7-.79 1.36.073.11.188-.02 2.856-.606 1.543-.28 1.841-.315.833.388.091.395-.328.807-1.969.486-2.309.462-3.439.813-.042.03.049.061 1.549.146.662.036h1.622l3.02.225.79.522.474.638-.079.485-1.215.62-1.64-.389-3.829-.91-1.312-.329h-.182v.11l1.093 1.068 2.006 1.81 2.509 2.33.127.578-.322.455-.34-.049-2.205-1.657-.851-.747-1.926-1.62h-.128v.17l.444.649 2.345 3.521.122 1.08-.17.353-.608.213-.668-.122-1.374-1.925-1.415-2.167-1.143-1.943-.14.08-.674 7.254-.316.37-.729.28-.607-.461-.322-.747.322-1.476.389-1.924.315-1.53.286-1.9.17-.632-.012-.042-.14.018-1.434 1.967-2.18 2.945-1.726 1.845-.414.164-.717-.37.067-.662.401-.589 2.388-3.036 1.44-1.882.93-1.086-.006-.158h-.055L4.132 18.56l-1.13.146-.487-.456.061-.746.231-.243 1.908-1.312-.006.006z'
const OPENAI = 'M9.205 8.658v-2.26c0-.19.072-.333.238-.428l4.543-2.616c.619-.357 1.356-.523 2.117-.523 2.854 0 4.662 2.212 4.662 4.566 0 .167 0 .357-.024.547l-4.71-2.759a.797.797 0 00-.856 0l-5.970 3.473zm10.609 8.8V12.060c0-.333-.143-.570-.429-.737l-5.970-3.473 1.950-1.118a.433.433 0 01.476 0l4.543 2.617c1.309.760 2.189 2.378 2.189 3.948 0 1.808-1.070 3.473-2.760 4.163zM7.802 12.703l-1.950-1.142c-.167-.095-.239-.238-.239-.428V5.899c0-2.545 1.950-4.472 4.591-4.472 1 0 1.927.333 2.712.928L8.230 5.067c-.285.166-.428.404-.428.737v6.898zM12 15.128l-2.795-1.570v-3.330L12 8.658l2.795 1.570v3.330L12 15.128zm1.796 7.230c-1 0-1.927-.332-2.712-.927l4.686-2.712c.285-.166.428-.404.428-.737v-6.898l1.974 1.142c.167.095.238.238.238.428v5.233c0 2.545-1.974 4.472-4.614 4.472zm-5.637-5.303l-4.544-2.617c-1.308-.761-2.188-2.378-2.188-3.948A4.482 4.482 0 014.210 6.327v5.423c0 .333.143.571.428.738l5.947 3.449-1.950 1.118a.432.432 0 01-.476 0zm-.262 3.900c-2.688 0-4.662-2.021-4.662-4.519 0-.190.024-.380.047-.570l4.686 2.710c.286.167.571.167.856 0l5.970-3.448v2.260c0 .190-.070.333-.237.428l-4.543 2.616c-.619.357-1.356.523-2.117.523zm5.899 2.830a5.947 5.947 0 005.827-4.756C22.287 18.339 24 15.840 24 13.296c0-1.665-.713-3.282-1.998-4.448.119-.500.190-.999.190-1.498 0-3.401-2.759-5.947-5.946-5.947-.642 0-1.260.095-1.880.310A5.962 5.962 0 0010.205 0a5.947 5.947 0 00-5.827 4.757C1.713 5.447 0 7.945 0 10.490c0 1.666.713 3.283 1.998 4.448-.119.500-.190 1-.190 1.499 0 3.401 2.759 5.946 5.946 5.946.642 0 1.260-.095 1.880-.309a5.960 5.960 0 004.162 1.713z'

/** The connected client's mark, guessed from the name it registered with; anything unknown gets a plug. */
function AppIcon({ name }: { name: string }) {
  const n = name.toLowerCase()
  const [d, color] = n.includes('claude') ? [CLAUDE, '#D97757'] : /codex|chatgpt|openai/.test(n) ? [OPENAI, 'currentColor'] : []
  return <span className="grid size-6 shrink-0 place-items-center rounded-md border border-ln bg-sf2 text-tx">
    {d ? <svg viewBox="0 0 24 24" width={14} height={14} fill={color} fillRule="evenodd" aria-hidden="true"><path d={d} /></svg> : <Icon name="plug" size={14} />}
  </span>
}

export function OAuthConnections() {
  const qc = useQueryClient()
  const key = ['oauth-connections', workspaceSlug]
  const list = useQuery({ queryKey: key, queryFn: () => api.oauthConnections(workspaceSlug), enabled: !!workspaceSlug })
  const revoke = useMutation({ mutationFn: api.revokeOAuth, onSuccess: () => qc.invalidateQueries({ queryKey: key }) })
  const error = list.error || revoke.error
  if (!list.data?.length && !error) return null
  return <section className="overflow-hidden rounded-xl border border-ln bg-sf" aria-labelledby="apps-title">
    <h2 id="apps-title" className="px-4 pt-3.5 pb-3 text-[15px] font-semibold">{tr('Подключённые приложения')}</h2>
    {!!list.data?.length && <div className="overflow-x-auto"><table className="w-full text-[13px]">
      <thead><tr className="border-t border-ln bg-sf2 text-left text-xs text-t3">
        <th scope="col" className="h-[30px] px-4 font-medium">{tr('Приложение')}</th>
        <th scope="col" className="px-3 font-medium">{tr('Права')}</th>
        <th scope="col" className="px-4"><span className="sr-only">{tr('Действие')}</span></th>
      </tr></thead>
      <tbody>{list.data.map(c => <tr key={c.id} className="border-t border-ln">
        <td className="px-4 py-2 font-medium break-words"><span className="flex items-center gap-2.5"><AppIcon name={c.name} />{c.name}</span></td>
        <td className="px-3 py-2 whitespace-nowrap text-t2">{c.scope.split(' ').includes('mcp:write') ? tr('Чтение и запись') : tr('Только чтение')}
          <span className="block text-xs text-t3">{c.expires_at ? tr('до {date}', { date: new Date(c.expires_at * 1000).toLocaleDateString(locale(), { day: 'numeric', month: 'short', year: 'numeric' }) }) : tr('До отзыва')}</span></td>
        <td className="px-4 py-2 text-right"><button className={btn} disabled={revoke.isPending} onClick={() => revoke.mutate(c.id)}>{tr('Отключить')}</button></td>
      </tr>)}</tbody>
    </table></div>}
    {error && <p role="alert" className="px-4 pb-3 text-sm text-rd">{errText(error)}</p>}
  </section>
}
