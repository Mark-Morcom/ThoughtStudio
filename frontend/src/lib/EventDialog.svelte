<script>
  // EventDialog — calm create/edit form for time-bound commitments. Timed
  // when times are given, day-level otherwise; multi-day spans only make
  // sense for day-level events. Promise-style: onClose(result) with
  // 'saved' | 'deleted' | null.
  import { TaskService } from './api.js'
  import { t as tr } from '../i18n/index.svelte.js'
  import { focus } from './focus.js'

  let { event = null, day = '', startMin = null, endMin = null, onClose = () => {} } = $props()

  function minToTime(m) {
    if (m == null) return ''
    return `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`
  }
  function timeToMin(s) {
    if (!s) return null
    const [h, m] = s.split(':').map(Number)
    return h * 60 + m
  }
  function today() { return new Date().toISOString().slice(0, 10) }

  function initialForm(ev, d, sMin, eMin) {
    return {
      title: ev?.title ?? '',
      evDay: ev?.day ?? d ?? today(),
      endDay: ev?.endDay ?? '',
      timed: ev?.startMin != null || (!ev && sMin != null),
      startT: minToTime(ev?.startMin ?? sMin) || '09:00',
      endT: minToTime(ev?.endMin ?? eMin) || '10:00',
      recurrence: ev?.recurrence ?? '',
      until: ev?.until ?? '',
      notes: ev?.notes ?? '',
    }
  }
  // svelte-ignore state_referenced_locally
  const init = initialForm(event, day, startMin, endMin)
  let title = $state(init.title)
  let evDay = $state(init.evDay)
  let endDay = $state(init.endDay)
  let timed = $state(init.timed)
  let startT = $state(init.startT)
  let endT = $state(init.endT)
  let recurrence = $state(init.recurrence)
  let until = $state(init.until)
  let notes = $state(init.notes)
  let err = $state('')
  let busy = $state(false)

  async function save() {
    if (!title.trim() || busy) return
    busy = true
    err = ''
    const hasTime = timed
    const startMin = hasTime ? timeToMin(startT) : 0
    const endMin = hasTime ? timeToMin(endT) : 0
    const ed = !hasTime && endDay && endDay > evDay ? endDay : ''
    const un = recurrence && until ? until : ''
    try {
      if (event?.id) {
        await TaskService.UpdateEvent({
          ...event, title: title.trim(), notes, day: evDay,
          endDay: ed || null, startMin: hasTime ? startMin : null, endMin: hasTime ? endMin : null,
          recurrence, until: un || null,
        })
      } else {
        await TaskService.CreateEvent(title.trim(), evDay, ed, startMin ?? 0, endMin ?? 0, hasTime, recurrence, un, notes)
      }
      onClose('saved')
    } catch (e) { err = String(e?.message ?? e); busy = false }
  }
  async function del() {
    if (!event?.id || busy) return
    busy = true
    err = ''
    try { await TaskService.DeleteEvent(event.id); onClose('deleted') }
    catch (e) { err = String(e?.message ?? e); busy = false }
  }
  function key(e) {
    if (e.key === 'Escape') { e.stopPropagation(); onClose(null) }
    if (e.key === 'Enter' && e.target.tagName !== 'TEXTAREA') save()
  }
</script>

<div class="evd-backdrop">
  <div class="evd" role="dialog" tabindex="-1" aria-label={tr(event?.id ? 'ev.edit' : 'ev.new')} onkeydown={key}>
    <h3>{tr(event?.id ? 'ev.edit' : 'ev.new')}</h3>
    <input class="ttl" bind:value={title} placeholder={tr('ev.title')} use:focus />
    <div class="row">
      <label>{tr('ev.date')}<input type="date" bind:value={evDay} /></label>
      {#if !timed}
        <label>{tr('ev.endDate')}<input type="date" bind:value={endDay} min={evDay} /></label>
      {/if}
    </div>
    <label class="chk"><input type="checkbox" bind:checked={timed} />{tr('ev.timed')}</label>
    {#if timed}
      <div class="row">
        <label>{tr('ev.start')}<input type="time" bind:value={startT} /></label>
        <label>{tr('ev.end')}<input type="time" bind:value={endT} min={startT} /></label>
      </div>
    {/if}
    <div class="row">
      <label>{tr('ev.recurrence')}
        <select bind:value={recurrence}>
          <option value="">{tr('ev.recur.none')}</option>
          <option value="daily">{tr('ev.recur.daily')}</option>
          <option value="weekdays">{tr('ev.recur.weekdays')}</option>
          <option value="weekly">{tr('ev.recur.weekly')}</option>
        </select>
      </label>
      {#if recurrence}
        <label>{tr('ev.until')}<input type="date" bind:value={until} min={evDay} /></label>
      {/if}
    </div>
    <textarea bind:value={notes} placeholder={tr('ev.notes')} rows="2"></textarea>
    {#if err}<p class="err">{err}</p>{/if}
    <div class="actions">
      {#if event?.id}<button class="ghost danger" onclick={del} disabled={busy}>{tr('ev.delete')}</button>{/if}
      <span class="sp"></span>
      <button class="ghost" onclick={() => onClose(null)}>{tr('ev.cancel')}</button>
      <button class="primary" onclick={save} disabled={!title.trim() || busy}>{tr('ev.save')}</button>
    </div>
  </div>
</div>

<style>
  .evd-backdrop { position: fixed; inset: 0; background: rgba(0,0,0,0.3); display: grid; place-items: center; z-index: 100; }
  .evd { width: 340px; max-width: calc(100vw - 40px); background: var(--card); border: 1px solid var(--line); border-radius: 12px; padding: 16px; display: flex; flex-direction: column; gap: 10px; box-shadow: 0 8px 30px rgba(0,0,0,0.25); }
  .evd h3 { margin: 0; font-size: 14px; font-weight: 600; }
  .ttl { font-size: 14px; padding: 6px 8px; border: 1px solid var(--line); border-radius: 6px; background: var(--inset, var(--card)); color: var(--ink); }
  .row { display: flex; gap: 10px; }
  .row label { flex: 1; display: flex; flex-direction: column; gap: 3px; font-size: 11px; color: var(--mute); min-width: 0; }
  .row input, .row select { font-size: 12.5px; padding: 4px 6px; border: 1px solid var(--line); border-radius: 5px; background: var(--inset, var(--card)); color: var(--ink); width: 100%; box-sizing: border-box; }
  .chk { display: flex; align-items: center; gap: 6px; font-size: 12.5px; color: var(--ink); cursor: pointer; }
  textarea { font-size: 12.5px; padding: 6px 8px; border: 1px solid var(--line); border-radius: 6px; background: var(--inset, var(--card)); color: var(--ink); resize: vertical; font-family: inherit; }
  .actions { display: flex; gap: 8px; align-items: center; }
  .sp { flex: 1; }
  .err { color: var(--danger); font-size: 12px; margin: 0; }
  .primary { background: var(--accent); color: #fff; border: none; border-radius: 6px; padding: 6px 14px; font-size: 12.5px; cursor: pointer; }
  .primary:disabled { opacity: 0.5; cursor: default; }
  .danger { color: var(--danger); }
</style>
