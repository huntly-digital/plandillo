import { type ReactNode, useState } from 'react'
import type { Category, Task } from './api'
import { tr } from './i18n'
import { Dialog, btn, btnPri, textInput } from './ui'

// The server refuses to move an open issue to a done status without a reason (saved as its note).
export const closesIssue = (t: Pick<Task, 'issue_kind' | 'area' | 'status_category'>, to?: { category: Category }) =>
  to?.category === 'done' && t.status_category !== 'done' && (!!t.issue_kind || t.area === 'issue')

// ask(title) opens the dialog and resolves to the reason, or null when cancelled; render dialog once.
export function useCloseReason(): [ask: (title: string) => Promise<string | null>, dialog: ReactNode] {
  const [open, setOpen] = useState<{ title: string; done: (reason: string | null) => void } | null>(null)
  const ask = (title: string) => new Promise<string | null>((resolve) =>
    setOpen({ title, done: (reason) => { setOpen(null); resolve(reason) } }))
  return [ask, open && <ReasonDialog title={open.title} done={open.done} />]
}

function ReasonDialog({ title, done }: { title: string; done: (reason: string | null) => void }) {
  const [value, setValue] = useState('')
  return <Dialog title={tr('Причина закрытия')} onClose={() => done(null)}>
    <form className="grid gap-3" onSubmit={(e) => { e.preventDefault(); if (value.trim()) done(value.trim()) }}>
      <label className="grid gap-1.5 text-sm text-t2">{tr('Почему закрывается замечание «{title}»?', { title })}
        <input autoFocus required className={textInput} value={value} onChange={(e) => setValue(e.target.value)} />
      </label>
      <div className="flex justify-end gap-2">
        <button type="button" className={btn} onClick={() => done(null)}>{tr('Отмена')}</button>
        <button className={btnPri} disabled={!value.trim()}>{tr('Закрыть')}</button>
      </div>
    </form>
  </Dialog>
}
