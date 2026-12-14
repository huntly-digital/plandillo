import { type ReactNode, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { agentName as actorLabel, api, fmtStamp } from './api'
import { CodexRunner } from './codex'
import { Icon } from './icons'
import { tr } from './i18n'
import { Select } from './ui'

const PANEL = 'rounded-xl border border-ln bg-sf' // no overflow-hidden: the selects' popovers must spill out
const BTN = 'inline-flex h-[30px] items-center gap-2 whitespace-nowrap rounded-md border border-ln bg-sf px-2.5 text-[13px] font-medium text-tx no-underline hover:bg-sk'
const COPY = 'absolute top-1.5 right-1.5 grid size-8 place-items-center rounded-md border border-ink bg-ink text-inkt hover:opacity-90'
const SUMMARY = 'flex cursor-pointer list-none items-center justify-between gap-2 font-medium [&::-webkit-details-marker]:hidden'
const CHEVRON = 'text-t3 motion-safe:transition-transform group-open:rotate-180'
const INPUT ='h-8 min-w-0 rounded-md border border-ln bg-sf px-2.5 text-[13px] text-tx'
const PRE = 'overflow-x-auto rounded-[10px] border border-ln bg-sf2 px-4 py-3 font-mono text-[12.5px] leading-[1.65] whitespace-pre text-t2'
const SKILLS = [
  ['plandillo', 'Рабочий процесс: задача, план, заметки, финиш. Его же сервер отправляет при подключении.'],
  ['plandillo-reference', 'Справочник: инструменты, поля, ошибки и ответы на частые вопросы.'],
  ['plandillo-setup', 'Подключение клиентов, установка навыков, хуки и разбор проблем.'],
  ['plandillo-infographics', 'Наглядные страницы и отчёты: структура, готовность, таблицы и HTML-графики.'],
] as const
// One file works for both: Claude Code and Codex share the hooks format and the Stop contract. plandillo-cli prints the
// reminder (stdout becomes context) and blocks the first stop of a turn that worked on a card without a board write,
// letting the second pass (stop_hook_active). Keep in step with skills/plandillo-setup/SKILL.md.
const HOOK = `{
  "hooks": {
    "SessionStart": [{ "hooks": [{ "type": "command", "command": "plandillo-cli hook session-start" }] }],
    "Stop": [{ "hooks": [{ "type": "command", "command": "plandillo-cli hook stop" }] }]
  }
}`

const shellQuote = (value: string) => "'" + value.replaceAll("'", "'\"'\"'") + "'"
const psQuote = (value: string) => "'" + value.replaceAll("'", "''") + "'"

const TERMINAL = 'Терминал: plandillo-cli'
const CLIENTS = ['Claude Code', 'Codex', 'Claude Desktop', TERMINAL, 'Другой клиент'] as const
type Client = typeof CLIENTS[number]
const METHODS = {
  workspace: 'Навыки и MCP этой доски',
  plugin: 'Плагин из GitHub',
  skills: 'Только навыки',
  mcp: 'Только MCP',
} as const
type Method = keyof typeof METHODS
// The call log's actor for each client, as service.AgentActor names it; "" (another client) matches its agent name.
const ACTORS: Record<Client, string> = { 'Claude Code': 'claude', Codex: 'codex', 'Claude Desktop': 'claude', [TERMINAL]: 'plandillo-cli', 'Другой клиент': '' }
// The same commands run in PowerShell.
const LOGIN: Partial<Record<Client, string>> = { 'Claude Code': 'claude mcp login plandillo', Codex: 'codex mcp login plandillo', [TERMINAL]: 'plandillo-cli login' }
const AGENT_CHECK = 'Перед работой вызови list_projects через своё подключение MCP plandillo. Если вызов не прошёл, не записывай результаты в доску другим способом, например через REST API, и попроси меня выполнить вход.'
const repo = 'huntly-digital/plandillo'
const local = 'http://localhost:7777/mcp' // the plugin's default board, skills/.mcp.json

function installCommand(client: Client, method: Method, address: string, windows: boolean) {
  if (client === TERMINAL) return windows
    ? `$env:PLANDILLO_URL=${psQuote(location.origin)}; irm ${psQuote(location.origin + '/api/cli/install.ps1')} | iex`
    : `curl -fsSL ${shellQuote(location.origin + '/api/cli/install.sh')} | PLANDILLO_URL=${shellQuote(location.origin)} sh`
  if (client === 'Другой клиент') return address
  if (client === 'Claude Desktop') return JSON.stringify({ mcpServers: { plandillo: {
    command: 'npx', args: ['-y', 'mcp-remote', address, ...(address.startsWith('http:') ? ['--allow-http'] : [])],
  } } }, null, 2)
  const codex = client === 'Codex'
  const agent = codex ? 'codex' : 'claude-code'
  const cli = codex ? 'codex' : 'claude'
  switch (method) {
    case 'workspace':
      return windows
        ? `$env:PLANDILLO_CLIENT='${agent}'; $env:PLANDILLO_URL=${psQuote(address)}; irm ${psQuote(location.origin + '/api/mcp/install.ps1')} | iex`
        : `curl -fsSL ${shellQuote(location.origin + '/api/mcp/install.sh')} | PLANDILLO_CLIENT=${agent} PLANDILLO_URL=${shellQuote(address)} sh`
    case 'plugin':
      return `${cli} plugin marketplace add ${repo}\n${cli} plugin ${codex ? 'add' : 'install'} plandillo@huntly-digital`
    case 'skills':
      return `npx skills add ${repo} --skill plandillo plandillo-reference plandillo-setup plandillo-infographics --agent ${agent}`
    case 'mcp':
      return codex ? `codex mcp add plandillo --url ${shellQuote(address)}`
        : `claude mcp add --transport http plandillo ${shellQuote(address)}\nclaude mcp login plandillo`
  }
}

/** A numbered step of the connect sequence; the numbers are real order, so they stay in an <ol>. */
function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return (
    <li className="grid grid-cols-[24px_minmax(0,1fr)] gap-3">
      <span aria-hidden="true" className="grid size-6 place-items-center rounded-full border border-ln2 text-xs font-semibold text-t2">{n}</span>
      <div className="grid min-w-0 gap-2"><span className="pt-0.5 text-sm font-medium">{title}</span>{children}</div>
    </li>
  )
}

export function McpAgent() {
  const [client, setClient] = useState<Client>('Claude Code')
  const [method, setMethod] = useState<Method>(location.origin + '/mcp' === local ? 'plugin' : 'workspace')
  const [codeMode, setCodeMode] = useState(false)
  const [agentName, setAgentName] = useState('')
  const [windows, setWindows] = useState(() => navigator.userAgent.includes('Windows'))
  const cli = client === 'Claude Code' || client === 'Codex'
  const terminal = client === TERMINAL
  const active = cli ? method : 'mcp'
  const useBoard = !terminal && (active === 'workspace' || active === 'mcp')
  const endpoint = location.origin + (codeMode ? '/mcp/code' : '/mcp')
  const address = client === 'Другой клиент' && agentName.trim() ? endpoint + '?' + new URLSearchParams({ agent: agentName.trim() }) : endpoint
  const command = installCommand(client, active, address, windows)
  const path = client === 'Codex' ? '~/.agents/skills/<name>/SKILL.md' : '~/.claude/skills/<name>/SKILL.md'
  const hookPath = client === 'Codex' ? '~/.codex/hooks.json' : '.claude/settings.json'
  const calls = useQuery({ queryKey: ['mcp-calls', 'all'], queryFn: () => api.mcpCalls('all') })
  const want = client === 'Другой клиент' ? agentName.trim().toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean).join('-') : ACTORS[client]
  // shortcut: only the newest 50 calls are searched; a client buried under 50 newer calls shows as not called yet.
  const lastOk = calls.data?.find((c) => c.status === 'ok' && (!want || c.actor === want))
  const login = LOGIN[client]

  const [copied, setCopied] = useState('')
  const [error, setError] = useState('')
  const copy = async (what: string, text: () => string | Promise<string>) => {
    try {
      if (!navigator.clipboard) throw new Error(tr('Буфер обмена недоступен. Выделите и скопируйте текст вручную.'))
      await navigator.clipboard.writeText(await text())
      setError('')
      setCopied(what)
      setTimeout(() => setCopied(''), 1500)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }
  const skill = (name: string) => async () => {
    const r = await fetch('/api/mcp/skill/' + name)
    if (!r.ok) throw new Error(`${r.status} ${r.statusText}`)
    return r.text()
  }
  const instructions = {
    workspace: 'Запустите в терминале, в Windows — в PowerShell. Установщик добавит все навыки и MCP в выбранный клиент. Подтвердите вход в браузере или воспользуйтесь командой входа из терминала.',
    plugin: client === 'Codex' ? 'Плагин содержит все навыки и MCP локальной доски {url}. Для другой доски выберите «Навыки и MCP этой доски». Выполните команды, откройте новый сеанс клиента и подтвердите доступ к пространству в настройках MCP.'
      : 'Плагин содержит все навыки и MCP локальной доски {url}. Для другой доски запускайте Claude Code с PLANDILLO_URL={board}. Выполните команды, откройте новый сеанс клиента и подтвердите доступ к пространству в настройках MCP.',
    skills: 'Запустите в папке проекта с установленным Node.js. Команда установит все навыки из GitHub. Для доступа к задачам добавьте MCP этой доски.',
    mcp: client === 'Codex' ? 'Выполните команду и подтвердите доступ в браузере. Если вход не открылся, выполните codex mcp login plandillo.'
      : 'Выполните команды в терминале и подтвердите доступ к пространству в браузере.',
  } as const
  const help = terminal ? tr('Скрипт скачает plandillo-cli из релиза на GitHub, сверит контрольную сумму и откроет вход в браузере. Агент без MCP вызывает те же инструменты командой plandillo-cli, например plandillo-cli get_today.')
    : client === 'Claude Desktop' ? tr('Добавьте запись в mcpServers файла claude_desktop_config.json и перезапустите Claude Desktop. Для запуска npx нужен Node.js.')
    : client === 'Другой клиент' ? tr('Вставьте адрес в настройки клиента, выберите Streamable HTTP и подтвердите вход через браузер.')
    : tr(instructions[active], { url: local, board: endpoint })
  const copyLabel = client === 'Claude Desktop' ? tr('Скопировать конфиг') : client === 'Другой клиент' ? tr('Копировать адрес') : tr('Скопировать команду')
  const block = (text: string, label: string) => (
    <div className="relative min-w-0 rounded-lg border border-ln bg-sf2">
      <pre className="whitespace-pre-wrap [overflow-wrap:anywhere] py-2.5 pr-12 pl-3 font-mono text-xs leading-relaxed" dir="ltr">{text}</pre>
      <button type="button" className={COPY} aria-label={label} title={label} onClick={() => copy(text, () => text)}>
        <Icon name={copied === text ? 'check' : 'doc'} size={14} />
      </button>
      <span className="sr-only" aria-live="polite">{copied === text ? tr('Скопировано') : ''}</span>
    </div>
  )
  const stepTitle =cli || terminal ? tr('Выполните в терминале') : client === 'Claude Desktop' ? tr('Добавьте конфиг в Claude Desktop') : tr('Вставьте адрес в клиент')
  return (
    <section className={PANEL} aria-labelledby="agent-install-title">
      <h2 id="agent-install-title" className="px-4 pt-3.5 pb-1 text-[15px] font-semibold">{tr('Подключить агента')}</h2>
      <ol className="flex flex-col gap-4 px-4 pt-2 pb-4">
        <Step n={1} title={tr('Выберите клиент и состав')}>
          <div className="flex flex-wrap gap-2">
            <Select label={tr('Клиент')} showLabel value={client} options={CLIENTS.map((c) => ({ value: c, label: tr(c) }))} onChange={setClient} />
            {cli && <Select label={tr('Способ установки')} value={active} options={(Object.keys(METHODS) as Method[]).map((m) => ({ value: m, label: tr(METHODS[m]) }))} onChange={setMethod} />}
            {(terminal || active === 'workspace') && <Select label={tr('Система')} showLabel value={windows ? 'windows' : 'unix'} options={[{ value: 'unix', label: 'macOS, Linux' }, { value: 'windows', label: 'Windows (PowerShell)' }]} onChange={(v) => setWindows(v === 'windows')} />}
            {useBoard && <Select label={tr('Режим MCP')} showLabel value={codeMode ? 'code' : 'tools'} options={[{ value: 'tools', label: 'MCP' }, { value: 'code', label: 'Code Mode' }]} onChange={(v) => setCodeMode(v === 'code')} />}
          </div>
          {client === 'Другой клиент' && <label className="flex flex-wrap items-center gap-2 text-[13px] text-t2">{tr('Имя агента')}
            <input className={INPUT} value={agentName} maxLength={48} placeholder={tr('Из запроса MCP')} onChange={e => setAgentName(e.target.value)} />
          </label>}
        </Step>
        <Step n={2} title={stepTitle}>
          {block(command, copyLabel)}
          <p className="break-words text-[13px] leading-snug text-t2">{help}</p>
          {error && <p role="alert" className="text-sm text-rd">{error}</p>}
        </Step>
        {active !== 'skills' && <Step n={3} title={tr('Проверьте подключение')}>
          <p className="text-[13px] text-t2">{terminal ? tr('Выполните plandillo-cli status: появятся доска, способ входа и доступные инструменты. Вызовы попадут в журнал вызовов.')
            : tr('Попросите агента показать проекты этого пространства. Вызов появится в журнале вызовов.')}</p>
          {lastOk ? <p className="flex items-center gap-1.5 text-[13px] text-dnt"><Icon name="check" size={14} />
            {tr('Есть успешный вызов от {client}: {tool}, {when}.', { client: actorLabel(lastOk.actor), tool: lastOk.tool, when: fmtStamp(lastOk.at) })}</p>
            : calls.data && <>
              <p className="text-[13px] text-t2">{tr('От этого клиента ещё не было успешных вызовов. Пока клиент не вошёл в MCP, агент может записывать через REST API, и записи получат имя владельца.')}</p>
              {login && <><p className="text-[13px] text-t2">{tr('Выполните вход. Команда работает и в PowerShell:')}</p>{block(login, tr('Скопировать команду'))}</>}
              {client === 'Claude Code' && <p className="text-[13px] text-t2">{tr('В Claude Code до версии 2.1.186 этой команды нет: запустите claude, введите /mcp, выберите plandillo и Authenticate. После входа откройте новый сеанс, чтобы появились инструменты.')}</p>}
              <p className="text-[13px] text-t2">{tr('Добавьте агенту проверку перед работой:')}</p>
              {block(tr(AGENT_CHECK), tr('Скопировать текст'))}
            </>}
        </Step>}
      </ol>
      <details className="group border-t border-ln px-4 py-2.5 text-[13px]">
        <summary className={SUMMARY}>{tr('Скачать отдельные навыки')}<span className={CHEVRON}><Icon name="chevron" size={15} /></span></summary>
        <div className="pt-3">
          <div className="mb-2 break-all font-mono text-xs text-t3">{cli ? path : tr('Вставьте в инструкции проекта')}</div>
          {SKILLS.map(([name, text]) => (
            <div key={name} className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-ln py-2.5">
              <span className="flex-[0_0_175px] font-mono text-[12.5px] font-medium">{name}</span>
              <span className="min-w-0 flex-[1_1_220px] text-[13px] text-t2">{tr(text)}</span>
              <button type="button" className={BTN} aria-label={tr('Скопировать SKILL.md') + ': ' + name} title={tr('Скопировать SKILL.md')} onClick={() => copy(name, skill(name))}>
                <Icon name={copied === name ? 'check' : 'doc'} size={14} />
              </button>
              <a className={BTN} aria-label={tr('Скачать') + ': ' + name} title={tr('Скачать')} href={'/api/mcp/skill/' + name} download={name + '-SKILL.md'}><Icon name="link" size={14} /></a>
            </div>
          ))}
        </div>
      </details>
      {cli && (
        <details className="group border-t border-ln px-4 py-2.5 text-[13px]">
          <summary className={SUMMARY}>{tr('Строгий режим (необязательно)')}<span className={CHEVRON}><Icon name="chevron" size={15} /></span></summary>
          <div className="mt-3 mb-2 flex flex-wrap items-center gap-3">
            <span className="min-w-0 truncate font-mono text-[12px] text-t3">{hookPath}</span>
            <span className="grow" />
            <button type="button" className={BTN} onClick={() => copy('hook', () => HOOK)}>
              <Icon name={copied === 'hook' ? 'check' : 'doc'} size={14} />{copied === 'hook' ? tr('Скопировано') : tr('Скопировать хук')}
            </button>
          </div>
          <p className="mb-2 text-[12px] text-t3">{tr('Хуки напоминают агенту про задачу при старте и просят сверку, если в ответе была работа по карточке, а записи на доску нет. Их выполняет plandillo-cli, поэтому они работают в macOS, Linux и Windows: сначала установите его через «Терминал: plandillo-cli».')}</p>
          <pre className={PRE}>{HOOK}</pre>
        </details>
      )}
      <CodexRunner />
    </section>
  )
}
