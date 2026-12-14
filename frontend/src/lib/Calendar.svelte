<script>
  import { untrack, onMount } from 'svelte'
  import { TaskService } from './api.js'
  import { t as tr } from '../i18n/index.svelte.js'
  import { focus } from './focus.js'
  import EventDialog from './EventDialog.svelte'

  let {
    savedState = {}, onState = () => {},
    revision = 0,
    onOpen,       // (taskId) => {}
    onChanged,    // () => {}
  } = $props()

  const MODES = ['month', 'week', 'day', 'agenda']
  const initial = untrack(() => savedState.calendar ?? {})
  let mode = $state(initial.mode ?? 'month')
  let cursor = $state(initial.cursor ?? today())           // anchor date (YYYY-MM-DD)
  let tasks = $state([])
  let events = $state([])
  let err = $state('')
  let evDialog = $state(null)  // {event?, day?} when the event dialog is open
  let addingDay = $state(initial.addingDay ?? null)
  let newTitle = $state(initial.newTitle ?? '')
  let creating = $state(false)
  $effect(() => {
    const calendar = { mode, cursor, addingDay, newTitle }
    untrack(() => onState({ calendar }))
  })

  function today() { return new Date().toISOString().slice(0, 10) }
  function toISO(d) {
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
  }
  function parseISO(s) { const [y, m, d] = s.split('-').map(Number); return new Date(y, m - 1, d) }
  function addDays(s, n) { const d = parseISO(s); d.setDate(d.getDate() + n); return toISO(d) }
  function dayOf(s) { return s ? s.slice(0, 10) : null }

  let loadVersion = 0
  $effect(() => { revision; mode; cursor; load() })

  async function load() {
    const version = ++loadVersion
    err = ''
    try {
      const { from, to } = range()
      const [nextTasks, nextEvents] = await Promise.all([
        TaskService.CalendarEntries(from, to),
        TaskService.EventsIn(from, to),
      ])
      if (version === loadVersion) { tasks = nextTasks; events = nextEvents ?? [] }
    } catch { if (version === loadVersion) err = tr('cal.loadErr') }
  }

  // Visible date window per mode.
  function range() {
    if (mode === 'month') {
      const d = parseISO(cursor)
      const first = new Date(d.getFullYear(), d.getMonth(), 1)
      const start = addDays(toISO(first), -first.getDay())
      return { from: start, to: addDays(start, 41) }
    }
    if (mode === 'week') {
      const d = parseISO(cursor)
      const start = addDays(cursor, -d.getDay())
      return { from: start, to: addDays(start, 6) }
    }
    if (mode === 'agenda') return { from: cursor, to: addDays(cursor, 30) }
    return { from: cursor, to: cursor }
  }

  function monthGrid() {
    const { from } = range()
    return Array.from({ length: 42 }, (_, i) => addDays(from, i))
  }
  function weekDays() {
    const { from } = range()
    return Array.from({ length: 7 }, (_, i) => addDays(from, i))
  }

  // Every date a task touches within the window.
  function taskDays(t) {
    const out = []
    const s = dayOf(t.startDate), f = dayOf(t.finishDate), due = dayOf(t.dueDate)
    if (s) out.push({ day: s, kind: 'start' })
    if (f && f !== s) out.push({ day: f, kind: 'finish' })
    if (s && f) {
      for (let d = addDays(s, 1); d < f; d = addDays(d, 1)) out.push({ day: d, kind: 'span' })
    }
    if (due) out.push({ day: due, kind: 'due' })
    if (t.isGanttMilestone && due) out.push({ day: due, kind: 'ms' })
    return out
  }

  function eventsFor(day) {
    return events.filter(o => o.day <= day && o.endDay >= day)
  }
  function evTime(o) {
    if (o.event.startMin == null) return ''
    const m = o.event.startMin
    return `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`
  }
  function openEvent(o) { evDialog = { event: o.event, day: o.day } }
  async function closeEventDialog(result) {
    evDialog = null
    if (result) { await load(); onChanged?.() }
  }

  function itemsFor(day) {
    const out = []
    for (const t of tasks) {
      for (const e of taskDays(t)) {
        if (e.day === day) out.push({ t, kind: e.kind })
      }
    }
    return out
  }

  function overdue() {
    const t = today()
    return tasks.filter(x => !x.completedAt && x.dueDate && dayOf(x.dueDate) < t)
  }

  function nav(n) {
    if (mode === 'month') {
      const d = parseISO(cursor); d.setMonth(d.getMonth() + n)
      cursor = toISO(d)
    } else if (mode === 'week') cursor = addDays(cursor, 7 * n)
    else cursor = addDays(cursor, n)
  }

  function label() {
    const d = parseISO(cursor)
    if (mode === 'month') return d.toLocaleDateString(undefined, { month: 'long', year: 'numeric' })
    if (mode === 'week') {
      const { from, to } = range()
      return `${from.slice(5).replace('-', ' ')} – ${to}`
    }
    if (mode === 'agenda') return tr('cal.agenda')
    return d.toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' })
  }

  async function addTask(day) {
    const title = newTitle.trim()
    if (!title) { addingDay = null; return }
    if (creating) return
    creating = true
    let captured = false
    try {
      const created = await TaskService.QuickCapture(title)
      captured = true
      addingDay = null
      newTitle = ''
      await TaskService.UpdateTask(created.id, title, '', day, 1)
      await load()
      onChanged?.()
    } catch { err = tr(captured ? 'cal.dateSaveErr' : 'cal.addErr') }
    finally { creating = false }
  }

  // ---- Time-grid (week/day clone) ----
  const HOUR_H = 48
  const SNAP = 15
  let nowMin = $state(null)
  onMount(() => {
    const f = () => { const d = new Date(); nowMin = d.getHours() * 60 + d.getMinutes() }
    f()
    const i = setInterval(f, 60000)
    return () => clearInterval(i)
  })

  function hasTime(v) { return v != null && String(v).length > 10 }
  function timeMinOf(v) { return hasTime(v) ? parseInt(String(v).slice(11, 13)) * 60 + parseInt(String(v).slice(14, 16)) : null }
  function fmtMin(m) { return `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}` }

  function timedBlocks(day) {
    const evs = events.filter(o => o.day === day && o.event.startMin != null).map(o => ({
      kind: 'event', o, key: 'e' + o.event.id + '-' + day,
      startMin: o.event.startMin, endMin: Math.max(o.event.endMin ?? o.event.startMin + 60, o.event.startMin + SNAP),
    }))
    const tks = tasks.filter(t => hasTime(t.dueDate) && String(t.dueDate).slice(0, 10) === day).map(t => ({
      kind: 'task', t, key: 't' + t.id,
      startMin: timeMinOf(t.dueDate), endMin: timeMinOf(t.dueDate) + 30,
    }))
    return layoutOverlaps([...evs, ...tks])
  }
  function layoutOverlaps(items) {
    const sorted = [...items].sort((a, b) => a.startMin - b.startMin || (b.endMin - b.startMin) - (a.endMin - a.startMin))
    const clusters = []
    let cur = [], curEnd = -1
    for (const it of sorted) {
      if (cur.length && it.startMin < curEnd) { cur.push(it); curEnd = Math.max(curEnd, it.endMin) }
      else { if (cur.length) clusters.push(cur); cur = [it]; curEnd = it.endMin }
    }
    if (cur.length) clusters.push(cur)
    for (const cluster of clusters) {
      const ends = []
      for (const it of cluster) {
        let c = ends.findIndex(end => end <= it.startMin)
        if (c === -1) { c = ends.length; ends.push(0) }
        ends[c] = it.endMin
        it.col = c
      }
      for (const it of cluster) it.cols = ends.length
    }
    return sorted
  }
  function allDayItems(day) {
    return {
      evs: eventsFor(day).filter(o => o.event.startMin == null),
      items: itemsFor(day).filter(it => !(it.kind === 'due' && hasTime(it.t.dueDate))),
    }
  }

  // Drag state: one active gesture at a time, window-level listeners.
  let drag = $state(null)   // {kind:'move'|'resize', key, day, minDelta, dayDelta}
  let sel = $state(null)    // {day, startMin, endMin} creation selection
  let busy = $state(false)

  function gridDelta(ev, startY, startX, colW) {
    const dy = ev.clientY - startY, dx = ev.clientX - startX
    return { minDelta: Math.round(dy / HOUR_H * 60 / SNAP) * SNAP, dayDelta: Math.round(dx / colW), dist: Math.abs(dy) + Math.abs(dx) }
  }

  function startMove(e, day, blk) {
    if (e.button !== 0 || busy) return
    e.stopPropagation()
    e.preventDefault()
    const startY = e.clientY, startX = e.clientX
    const colEl = e.currentTarget.closest('.tg-col')
    const colW = colEl.getBoundingClientRect().width
    const daysArr = mode === 'week' ? weekDays() : [cursor]
    const origIdx = daysArr.indexOf(day)
    const dur = blk.endMin - blk.startMin
    let moved = false, minDelta = 0, dayDelta = 0
    function mv(ev) {
      const g = gridDelta(ev, startY, startX, colW)
      if (!moved && g.dist < 5) return
      moved = true
      minDelta = g.minDelta
      const ns = blk.startMin + minDelta
      if (ns < 0) minDelta -= ns
      if (ns + dur > 1440) minDelta -= ns + dur - 1440
      dayDelta = Math.max(-origIdx, Math.min(daysArr.length - 1 - origIdx, g.dayDelta))
      drag = { kind: 'move', key: blk.key, day, minDelta, dayDelta }
    }
    function up() {
      window.removeEventListener('pointermove', mv)
      window.removeEventListener('pointerup', up)
      const d = drag
      drag = null
      if (!moved) { blk.kind === 'event' ? openEvent(blk.o) : onOpen?.(blk.t.id); return }
      if (!minDelta && !dayDelta) return
      commitMove(blk, dayDelta, minDelta)
    }
    window.addEventListener('pointermove', mv)
    window.addEventListener('pointerup', up)
  }

  async function commitMove(blk, dayDelta, minDelta) {
    if (busy) return
    busy = true
    err = ''
    try {
      if (blk.kind === 'event') {
        const base = blk.o.event
        const dur = blk.endMin - blk.startMin
        const ev = { ...base, day: addDays(base.day, dayDelta), startMin: blk.startMin + minDelta, endMin: blk.startMin + minDelta + dur }
        if (base.endDay) ev.endDay = addDays(base.endDay, dayDelta)
        await TaskService.UpdateEvent(ev)
      } else {
        const detail = await TaskService.Detail(blk.t.id)
        const newDay = addDays(String(blk.t.dueDate).slice(0, 10), dayDelta)
        const m = timeMinOf(blk.t.dueDate) + minDelta
        const due = `${newDay} ${fmtMin(m)}`
        await TaskService.UpdateTask(blk.t.id, detail.title, detail.description ?? '', due, detail.priority ?? 1)
      }
      await load()
      onChanged?.()
    } catch { err = tr('cal.moveErr') }
    finally { busy = false }
  }

  function startResize(e, day, blk) {
    if (e.button !== 0 || busy) return
    e.stopPropagation()
    e.preventDefault()
    const startY = e.clientY
    const colW = e.currentTarget.closest('.tg-col').getBoundingClientRect().width
    let moved = false, minDelta = 0
    function mv(ev) {
      const g = gridDelta(ev, startY, ev.clientX, colW)
      if (!moved && Math.abs(ev.clientY - startY) < 4) return
      moved = true
      minDelta = g.minDelta
      if (blk.endMin + minDelta > 1440) minDelta = 1440 - blk.endMin
      if (blk.endMin + minDelta < blk.startMin + SNAP) minDelta = blk.startMin + SNAP - blk.endMin
      drag = { kind: 'resize', key: blk.key, day, minDelta, dayDelta: 0 }
    }
    function up() {
      window.removeEventListener('pointermove', mv)
      window.removeEventListener('pointerup', up)
      const d = drag
      drag = null
      if (!moved || !minDelta) return
      commitResize(blk, minDelta)
    }
    window.addEventListener('pointermove', mv)
    window.addEventListener('pointerup', up)
  }

  async function commitResize(blk, minDelta) {
    if (busy) return
    busy = true
    err = ''
    try {
      await TaskService.UpdateEvent({ ...blk.o.event, endMin: blk.endMin + minDelta })
      await load()
      onChanged?.()
    } catch { err = tr('cal.moveErr') }
    finally { busy = false }
  }

  function startCreate(e, day) {
    if (e.button !== 0 || busy) return
    if (e.target.closest('.tg-blk')) return
    e.preventDefault()
    const rect = e.currentTarget.getBoundingClientRect()
    const at = (clientY) => Math.max(0, Math.min(1440 - SNAP, Math.round((clientY - rect.top) / HOUR_H * 60 / SNAP) * SNAP))
    const startMin = at(e.clientY)
    sel = { day, startMin, endMin: startMin + SNAP * 2 }
    function mv(ev) {
      const cur = at(ev.clientY)
      sel = { day, startMin: Math.min(startMin, cur), endMin: Math.max(startMin + SNAP, cur) }
    }
    function up() {
      window.removeEventListener('pointermove', mv)
      window.removeEventListener('pointerup', up)
      const done = sel
      sel = null
      if (done.endMin - done.startMin >= SNAP) evDialog = { day, startMin: done.startMin, endMin: done.endMin }
    }
    window.addEventListener('pointermove', mv)
    window.addEventListener('pointerup', up)
  }

  function blkStyle(blk) {
    const isDrag = drag && drag.key === blk.key
    const sm = blk.startMin + (isDrag && drag.kind === 'move' ? drag.minDelta : 0)
    const em = blk.endMin + (isDrag ? drag.minDelta : 0)
    const top = sm / 60 * HOUR_H
    const h = Math.max((em - sm) / 60 * HOUR_H, 14)
    const w = 100 / blk.cols
    const left = blk.col * w
    return `top:${top}px;height:${h}px;left:calc(${left}% + 1px);width:calc(${w}% - 3px)${isDrag ? ';opacity:.75;z-index:5' : ''}`
  }

  function dayNum(s) { return s.slice(8) }
  const weekdayNames = $derived([0,1,2,3,4,5,6].map(i =>
    new Date(2024, 0, 7 + i).toLocaleDateString(undefined, { weekday: 'short' })))
</script>

<div class="cal">
  <div class="cal-top">
    <div class="cal-nav">
      <button class="mini" onclick={() => nav(-1)}>←</button>
      <button class="mini" onclick={() => cursor = today()}>{tr('cal.today')}</button>
      <button class="mini" onclick={() => nav(1)}>→</button>
      <h1>{label()}</h1>
      <button class="mini evt-add" title={tr('ev.new')} onclick={() => evDialog = { day: cursor }}>◇ {tr('ev.addEvent')}</button>
    </div>
    <div class="cal-modes">
      {#each MODES as m}
        <button class="mini" class:sel={mode === m} onclick={() => mode = m}>{tr('cal.' + m)}</button>
      {/each}
    </div>
  </div>
  {#if err}<p class="err">{err}</p>{/if}

  {#if mode === 'month'}
    <div class="wk-head">
      {#each weekdayNames as w}<span>{w}</span>{/each}
    </div>
    <div class="grid">
      {#each monthGrid() as day}
        {@const items = itemsFor(day)}
        {@const otherMonth = day.slice(0, 7) !== cursor.slice(0, 7)}
        <div class="cell" class:other={otherMonth} class:today={day === today()}>
          <div class="cell-head">
            <span class="num">{dayNum(day)}</span>
            <button class="cell-add" title={tr('cal.add')}
              onclick={() => { addingDay = day; newTitle = '' }}>+</button>
          </div>
          {#if addingDay === day}
            <input class="add-in" readonly={creating} aria-busy={creating} bind:value={newTitle} use:focus
              placeholder={tr('cal.addPlaceholder')}
              onkeydown={(e) => { if (e.key === 'Enter') addTask(day); if (e.key === 'Escape') addingDay = null }}
              onblur={() => { if (!newTitle.trim()) addingDay = null }} />
          {/if}
          {#each eventsFor(day).slice(0, 2) as o}
            <button class="ev evt" onclick={() => openEvent(o)} title={o.event.title}>
              <span class="evt-time">{evTime(o) || '◆'}</span>{o.event.title}
            </button>
          {/each}
          {#each items.slice(0, Math.max(4 - Math.min(eventsFor(day).length, 2), 2)) as it}
            <button class="ev" class:done={it.t.completedAt} data-k={it.kind}
              onclick={() => onOpen?.(it.t.id)}>
              {#if it.kind === 'due'}<span class="dot due"></span>
              {:else if it.kind === 'start'}<span class="dot start"></span>
              {:else if it.kind === 'finish'}<span class="dot finish"></span>
              {:else if it.kind === 'ms'}<span class="dot ms">◆</span>
              {:else}<span class="dot span"></span>{/if}
              {it.t.title}
            </button>
          {/each}
          {#if items.length > 4}
            <span class="more">{items.length - 4} {tr('cal.more')}</span>
          {/if}
        </div>
      {/each}
    </div>

  {:else if mode === 'week' || mode === 'day'}
    {@const days = mode === 'week' ? weekDays() : [cursor]}
    <div class="tg">
      <div class="tg-scroll">
      <div class="tg-allday" style="grid-template-columns: 44px repeat({days.length}, 1fr)">
        <div class="tg-corner"></div>
        {#each days as day}
          {@const ad = allDayItems(day)}
          <div class="tg-adlane" class:today={day === today()}>
            <header class:today={day === today()}>
              {parseISO(day).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric' })}
              <button class="cell-add" onclick={() => { addingDay = day; newTitle = '' }}>+</button>
            </header>
            {#if addingDay === day}
              <input class="add-in" readonly={creating} aria-busy={creating} bind:value={newTitle} use:focus
                placeholder={tr('cal.addPlaceholder')}
                onkeydown={(e) => { if (e.key === 'Enter') addTask(day); if (e.key === 'Escape') addingDay = null }}
                onblur={() => { if (!newTitle.trim()) addingDay = null }} />
            {/if}
            {#each ad.evs as o}
              <button class="ev evt ad" onclick={() => openEvent(o)} title={o.event.title}>{o.event.title}</button>
            {/each}
            {#each ad.items as it}
              <button class="ev ad" class:done={it.t.completedAt} data-k={it.kind} onclick={() => onOpen?.(it.t.id)}>
                {#if it.kind === 'due'}<span class="dot due"></span>
                {:else if it.kind === 'start'}<span class="dot start"></span>
                {:else if it.kind === 'finish'}<span class="dot finish"></span>
                {:else if it.kind === 'ms'}<span class="dot ms">◆</span>
                {:else}<span class="dot span"></span>{/if}
                {it.t.title}
              </button>
            {/each}
          </div>
        {/each}
      </div>
        <div class="tg-grid" style="grid-template-columns: 44px repeat({days.length}, 1fr)">
          <div class="tg-hours">
            {#each Array.from({ length: 24 }, (_, h) => h) as h}
              <div class="tg-hour" style="height:{HOUR_H}px">{h === 0 ? '' : String(h).padStart(2, '0') + ':00'}</div>
            {/each}
          </div>
          {#each days as day}
            <!-- svelte-ignore a11y_no_static_element_interactions -->
            <div class="tg-col" class:today={day === today()}
              class:drop-hint={drag && drag.kind === 'move' && drag.dayDelta !== 0 && day === days[days.indexOf(drag.day) + drag.dayDelta]}
              onpointerdown={(e) => startCreate(e, day)}>
              {#each Array.from({ length: 24 }, (_, h) => h) as h}
                <div class="tg-line" style="top:{h * HOUR_H}px"></div>
              {/each}
              {#each timedBlocks(day) as blk (blk.key)}
                <div class="tg-blk" class:evt={blk.kind === 'event'} class:done={blk.kind === 'task' && blk.t.completedAt}
                  role="button" tabindex="0"
                  style={blkStyle(blk)}
                  title={blk.kind === 'event' ? blk.o.event.title : blk.t.title}
                  onpointerdown={(e) => startMove(e, day, blk)}
                  onkeydown={(e) => { if (e.key === 'Enter') blk.kind === 'event' ? openEvent(blk.o) : onOpen?.(blk.t.id) }}>
                  <span class="tb-time">{fmtMin(blk.startMin + (drag && drag.key === blk.key && drag.kind === 'move' ? drag.minDelta : 0))}</span>
                  <span class="tb-title">{blk.kind === 'event' ? blk.o.event.title : blk.t.title}</span>
                  {#if blk.kind === 'event'}
                    <!-- svelte-ignore a11y_no_static_element_interactions -->
                    <span class="tb-resize" onpointerdown={(e) => startResize(e, day, blk)}></span>
                  {/if}
                </div>
              {/each}
              {#if sel && sel.day === day}
                <div class="tg-sel" style="top:{sel.startMin / 60 * HOUR_H}px;height:{(sel.endMin - sel.startMin) / 60 * HOUR_H}px">
                  <span class="tb-time">{fmtMin(sel.startMin)}</span>
                </div>
              {/if}
              {#if day === today() && nowMin != null}
                <div class="tg-now" style="top:{nowMin / 60 * HOUR_H}px"></div>
              {/if}
            </div>
          {/each}
        </div>
      </div>
    </div>

  {:else}
    <!-- agenda -->
    <div class="agenda">
      {#each Array.from({ length: 30 }, (_, i) => addDays(cursor, i)) as day}
        {@const items = itemsFor(day)}
        {@const evs = eventsFor(day)}
        {#if items.length || evs.length}
          <h3 class:today={day === today()}>
            {parseISO(day).toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'short' })}
          </h3>
          {#each evs as o}
            <button class="ev row evt" onclick={() => openEvent(o)}>
              <span class="kind">{evTime(o) || tr('ev.allDay')}</span>{o.event.title}
            </button>
          {/each}
          {#each items as it}
            <button class="ev row" class:done={it.t.completedAt} data-k={it.kind}
              onclick={() => onOpen?.(it.t.id)}>
              <span class="kind">{tr('cal.kind.' + it.kind)}</span>{it.t.title}
            </button>
          {/each}
        {/if}
      {/each}
      {#if !tasks.length && !events.length}<p class="none">{tr('cal.empty')}</p>{/if}
    </div>
  {/if}

  {#if overdue().length && mode !== 'day'}
    <details class="overdue-box">
      <summary>{tr('cal.overdue')} ({overdue().length})</summary>
      {#each overdue() as t}
        <button class="ev row" data-k="due" onclick={() => onOpen?.(t.id)}>
          <span class="kind">{t.dueDate.slice(0, 10)}</span>{t.title}
        </button>
      {/each}
    </details>
  {/if}
  {#if evDialog}
    <EventDialog event={evDialog.event ?? null} day={evDialog.day} startMin={evDialog.startMin ?? null} endMin={evDialog.endMin ?? null} onClose={closeEventDialog} />
  {/if}
</div>

<style>
  .cal { display: flex; flex-direction: column; height: 100%; min-height: 0; }
  .cal-top { display: flex; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 10px; flex-wrap: wrap; }
  .cal-nav { display: flex; align-items: center; gap: 6px; }
  .cal-nav h1 { font-size: 16px; margin: 0 0 0 8px; }
  .cal-modes { display: flex; gap: 4px; }
  .mini { border: 1px solid var(--line); background: var(--card); border-radius: 5px; padding: 4px 10px; font-size: 12px; cursor: pointer; color: var(--ink); }
  .mini.sel { border-color: var(--accent); color: var(--accent); }
  .err { color: var(--danger); font-size: 13px; }

  .wk-head { display: grid; grid-template-columns: repeat(7, 1fr); font-size: 11px; color: var(--mute); padding: 0 2px 4px; }
  .wk-head span { text-align: center; }
  .grid { flex: 1; display: grid; grid-template-columns: repeat(7, 1fr); grid-auto-rows: minmax(84px, 1fr); gap: 4px; min-height: 0; }
  .cell {
    border: 1px solid var(--line); border-radius: 6px; padding: 4px 5px;
    background: color-mix(in srgb, var(--card) 75%, transparent);
    display: flex; flex-direction: column; gap: 2px; overflow: hidden;
  }
  .cell.other { opacity: .45; }
  .cell.today { border-color: var(--accent); }
  .cell-head { display: flex; justify-content: space-between; align-items: center; }
  .num { font-size: 11px; color: var(--mute); }
  .cell-add { border: 0; background: none; color: var(--mute); cursor: pointer; font-size: 12px; padding: 0 3px; opacity: 0; }
  .cell:hover .cell-add { opacity: 1; }
  .cell-add:hover { color: var(--accent); }

  .ev {
    display: flex; align-items: center; gap: 5px; width: 100%;
    border: 0; background: none; text-align: left; font-size: 11.5px; color: var(--ink);
    padding: 1px 2px; border-radius: 3px; cursor: pointer; overflow: hidden;
    text-overflow: ellipsis; white-space: nowrap;
  }
  .ev:hover { background: var(--hover); }
  .ev.row { padding: 4px 6px; font-size: 12.5px; border-bottom: 1px solid var(--line); border-radius: 0; }
  .ev.done { opacity: .5; text-decoration: line-through; }
  .dot { width: 7px; height: 7px; border-radius: 50%; flex-shrink: 0; }
  .dot.due { background: var(--accent); }
  .dot.start { background: #4a7a4a; }
  .dot.finish { background: #a05a2c; }
  .dot.span { background: var(--mute); border-radius: 2px; }
  .dot.ms { color: var(--accent); font-size: 8px; width: auto; height: auto; background: none; }
  .kind { font-size: 10px; color: var(--mute); text-transform: uppercase; letter-spacing: .3px; min-width: 44px; flex-shrink: 0; }
  .ev.evt { color: var(--accent); }
  .ev.evt:hover { background: color-mix(in srgb, var(--accent) 12%, transparent); }
  .evt-time { font-size: 10px; color: var(--accent); opacity: 0.8; min-width: 30px; flex-shrink: 0; font-variant-numeric: tabular-nums; }
  .evt-add { color: var(--accent); }
  .more { font-size: 10px; color: var(--mute); }

  .ev.ad { font-size: 11px; padding: 1px 4px; }
  .tg { flex: 1; display: flex; flex-direction: column; min-height: 0; border: 1px solid var(--line); border-radius: 8px; overflow: hidden; background: color-mix(in srgb, var(--card) 70%, transparent); }
  .tg-allday { display: grid; gap: 0; border-bottom: 2px solid var(--line); position: sticky; top: 0; z-index: 8; background: var(--panel); max-height: 140px; overflow-y: auto; }
  .tg-corner { border-right: 1px solid var(--line); }
  .tg-adlane { padding: 4px 5px 6px; border-right: 1px solid var(--line); display: flex; flex-direction: column; gap: 2px; min-width: 0; }
  .tg-adlane.today { background: color-mix(in srgb, var(--accent) 5%, transparent); }
  .tg-adlane header { display: flex; justify-content: space-between; align-items: center; font-size: 12px; color: var(--mute); margin-bottom: 2px; }
  .tg-adlane header.today { color: var(--accent); font-weight: 600; }
  .tg-scroll { flex: 1; overflow-y: auto; min-height: 0; }
  .tg-grid { display: grid; position: relative; }
  .tg-hours { border-right: 1px solid var(--line); }
  .tg-hour { font-size: 10px; color: var(--mute); text-align: right; padding: 0 5px; box-sizing: border-box; transform: translateY(-5px); font-variant-numeric: tabular-nums; }
  .tg-col { position: relative; border-right: 1px solid var(--line); height: 1152px; cursor: crosshair; }
  .tg-col.today { background: color-mix(in srgb, var(--accent) 4%, transparent); }
  .tg-col.drop-hint { background: color-mix(in srgb, var(--accent) 10%, transparent); }
  .tg-line { position: absolute; left: 0; right: 0; border-top: 1px solid color-mix(in srgb, var(--line) 55%, transparent); pointer-events: none; }
  .tg-blk {
    position: absolute; border-radius: 5px; padding: 2px 6px; overflow: hidden;
    font-size: 11px; cursor: grab; user-select: none; touch-action: none;
    background: color-mix(in srgb, var(--mute) 22%, var(--card));
    border-left: 3px solid var(--mute);
    display: flex; flex-direction: column; color: var(--ink);
  }
  .tg-blk:active { cursor: grabbing; }
  .tg-blk.evt { background: color-mix(in srgb, var(--accent) 22%, var(--card)); border-left-color: var(--accent); }
  .tg-blk.done { opacity: .55; }
  .tg-blk.done .tb-title { text-decoration: line-through; }
  .tb-time { font-size: 9.5px; color: var(--mute); font-variant-numeric: tabular-nums; flex-shrink: 0; }
  .tg-blk.evt .tb-time { color: var(--accent); }
  .tb-title { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .tb-resize { position: absolute; bottom: 0; left: 0; right: 0; height: 7px; cursor: ns-resize; }
  .tg-sel { position: absolute; left: 1px; right: 2px; border-radius: 5px; background: color-mix(in srgb, var(--accent) 30%, transparent); border: 1px dashed var(--accent); pointer-events: none; padding: 2px 6px; font-size: 10px; color: var(--accent); }
  .tg-now { position: absolute; left: 0; right: 0; border-top: 2px solid var(--danger, #c44); pointer-events: none; z-index: 4; }
  .tg-now::before { content: ''; position: absolute; left: -1px; top: -5px; width: 8px; height: 8px; border-radius: 50%; background: var(--danger, #c44); }
  .none { font-size: 11.5px; color: var(--mute); text-align: center; }

  .agenda h3 { font-size: 13px; margin: 14px 0 4px; color: var(--ink); }
  .agenda h3.today { color: var(--accent); }
  .add-in { width: 100%; font-size: 12px; border: 1px solid var(--accent); border-radius: 4px; padding: 4px 6px; background: var(--card); color: var(--ink); }
  .overdue-box { margin-top: 12px; font-size: 12px; }
  .overdue-box summary { cursor: pointer; color: var(--danger); margin-bottom: 4px; }
</style>
