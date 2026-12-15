<script>
  import { untrack, onDestroy } from 'svelte'
  import { TaskService } from './api.js'
  import { t as tr } from '../i18n/index.svelte.js'
  import { focus } from './focus.js'

  let {
    savedDraft = null, onDraft = () => {},
    taskId,
    lists,
    onClose,          // () => {}
    onNavigate,       // (taskId) => {}  — drill into a child / breadcrumb
    onChanged,        // () => {}        — data mutated
    offerUndo,        // (label, fn) => {} — optional undo affordance
    onBoard,          // (taskId, title) => {} — open subtask Kanban board
  } = $props()

  let detail = $state(null)
  let title = $state('')
  let description = $state('')
  let startDate = $state('')
  let finishDate = $state('')
  let depQuery = $state('')
  let depHits = $state([])
  let dueDate = $state('')
  let priority = $state(1)
  let newSub = $state('')
  let addingSub = $state(false)
  let showCompleted = $state(false)
  let err = $state('')
  let dirty = $state(false)

  let loadVersion = 0
  let disposed = false
  onDestroy(() => { disposed = true; loadVersion++ })
  $effect(() => { const id = taskId; untrack(() => load(id, true)) })

  async function load(id, restoreDraft = false) {
    if (disposed || id !== taskId) return
    const version = ++loadVersion
    err = ''
    if (detail?.task.id !== id) detail = null
    let next
    try { next = await TaskService.Detail(id) }
    catch (e) { if (version === loadVersion) err = String(e?.message ?? e); return }
    if (version !== loadVersion) return
    detail = next
    title = detail.task.title
    description = detail.task.description ?? ''
    dueDate = detail.task.dueDate ?? ''
    startDate = detail.task.startDate ?? ''
    finishDate = detail.task.finishDate ?? ''
    priority = detail.task.priority
    dirty = false
    depQuery = ''
    depHits = []
    const draft = untrack(() => savedDraft)
    if (restoreDraft && draft?.taskId === id) {
      title = draft.title
      description = draft.description
      dueDate = draft.dueDate
      startDate = draft.startDate
      finishDate = draft.finishDate
      priority = draft.priority
      newSub = draft.newSub
      stepsText = draft.stepsText
      addingSub = !!newSub
      breakingDown = !!stepsText
      dirty = draft.dirty
    }
  }

  let saving = $state(null)
  async function save() {
    if (saving) return saving
    if (!dirty) return true
    const values = { id: detail.task.id, title, description, dueDate, priority, startDate, finishDate }
    err = ''
    saving = (async () => {
      try {
        await TaskService.UpdateTask(values.id, values.title, values.description, values.dueDate || null, values.priority)
        await TaskService.SetDates(values.id, values.startDate, values.finishDate)
        dirty = title !== values.title || description !== values.description || dueDate !== values.dueDate || priority !== values.priority || startDate !== values.startDate || finishDate !== values.finishDate
        if (!dirty) await load(values.id)
        onChanged?.()
        return !dirty
      } catch (e) { err = String(e?.message ?? e); return false }
      finally { saving = null }
    })()
    return saving
  }

  export async function prepareToLeave(switchingTabs = false) {
    if (!switchingTabs && (newSub.trim() || stepsText.trim())) { err = tr('tabs.finishDetail'); return false }
    return await save()
  }

  async function toggleComplete() {
    err = ''
    try {
      if (detail.task.completedAt) await TaskService.ReopenTask(detail.task.id)
      else await TaskService.CompleteTask(detail.task.id)
      await load(detail.task.id)
      onChanged?.()
    } catch (e) {
      err = detail.task.completedAt ? String(e?.message ?? e)
        : tr('detail.blocked')
    }
  }

  async function del() {
    const id = detail.task.id
    const t = detail.task.title
    err = ''
    try { await TaskService.DeleteTask(id) }
    catch (e) { err = String(e?.message ?? e); return }
    offerUndo?.(`Deleted “${t}”`, () => TaskService.RestoreTask(id))
    onClose(); onChanged?.()
  }

  async function restoreArchive() {
    err = ''
    try {
      await TaskService.UnarchiveTask(detail.task.id)
      await load(detail.task.id)
      onChanged?.()
    } catch (e) { err = String(e?.message ?? e) }
  }

  async function postpone(days) {
    err = ''
    try {
      await TaskService.PostponeTask(detail.task.id, days)
      await load(detail.task.id)
      onChanged?.()
    } catch (e) { err = String(e?.message ?? e) }
  }

  async function addSub() {
    const t = newSub.trim()
    if (!t) { addingSub = false; return }
    err = ''
    try {
      await TaskService.CreateTask(detail.task.listId, detail.task.id, t)
      newSub = ''
      await load(detail.task.id)
      onChanged?.()
    } catch (e) { err = String(e?.message ?? e) }
  }

  // Guided breakdown: type one step per line, edit freely, save all at once.
  let breakingDown = $state(false)
  let stepsText = $state('')
  $effect(() => {
    if (!detail) return
    const draft = dirty || newSub.trim() || stepsText.trim()
      ? { taskId: detail.task.id, title, description, dueDate, startDate, finishDate, priority, dirty, newSub, stepsText }
      : null
    untrack(() => onDraft(draft))
  })

  async function saveBreakdown() {
    const steps = stepsText.split('\n').map(s => s.trim()).filter(Boolean)
    err = ''
    try {
      if (steps.length) await TaskService.Breakdown(detail.task.id, steps)
      breakingDown = false; stepsText = ''
      await load(detail.task.id)
      onChanged?.()
    } catch (e) { err = String(e?.message ?? e) }
  }

  async function toggleFocus() {
    await TaskService.SetFocus(detail.task.id, !detail.task.isFocus)
    await load(detail.task.id)
    onChanged?.()
  }

  async function completeChild(t) {
    err = ''
    try { await TaskService.CompleteTask(t.id) }
    catch (e) { err = tr('tasklist.blocked', { title: t.title }); return }
    await load(detail.task.id); onChanged?.()
  }

  async function reopenChild(t) {
    await TaskService.ReopenTask(t.id)
    await load(detail.task.id); onChanged?.()
  }

  async function moveToList(e) {
    const lid = +e.target.value
    if (lid === detail.task.listId) return
    err = ''
    try {
      await TaskService.MoveTask(detail.task.id, lid, null, 1 << 30)
      await load(detail.task.id); onChanged?.()
    } catch (e2) { err = String(e2?.message ?? e2) }
  }

  function fmt(ts) {
    return new Date(ts * 1000).toLocaleString()
  }
</script>

{#if detail}
<div class="panel" aria-busy={!!saving}>
  <div class="crumbs">
    <button class="close" onclick={onClose} title={tr('common.close')}>×</button>
    <button type="button" class="crumb" onclick={() => onNavigate('list:' + detail.task.listId)}>{detail.listName}</button>
    {#each detail.breadcrumb as b}
      <span class="sep">/</span>
      <button class="crumb" onclick={() => onNavigate(b.id)}>{b.title}</button>
    {/each}
  </div>

  <div class="body">
    {#if err}<div class="err">{err}</div>{/if}

    <div class="title-row">
      <input type="checkbox" checked={!!detail.task.completedAt}
        title={detail.task.completedAt ? tr('detail.reopen') : tr('tasklist.complete')}
        onchange={toggleComplete} />
      <input class="title-in" class:done={detail.task.completedAt} readonly={!!saving} bind:value={title}
        oninput={() => dirty = true} onblur={save}
        onkeydown={(e) => e.key === 'Enter' && e.target.blur()} />
    </div>

    <textarea class="desc" placeholder={tr('detail.description')} rows="4"
      readonly={!!saving} bind:value={description} oninput={() => dirty = true} onblur={save}></textarea>

    <div class="fields">
      <label>{tr('detail.due')}
        <span class="due-wrap">
          <input type="text" class="due-in" placeholder={tr('detail.duePlaceholder')} readonly={!!saving} bind:value={dueDate}
            onchange={() => { dirty = true; save() }} />
          <button class="post" title={tr('detail.postpone1')} onclick={() => postpone(1)}>+1d</button>
          <button class="post" title={tr('detail.postpone7')} onclick={() => postpone(7)}>+1w</button>
        </span>
      </label>
      <label>{tr('detail.startDate')}
        <input type="text" class="due-in" placeholder={tr('detail.startPlaceholder')} readonly={!!saving} bind:value={startDate}
          onchange={() => { dirty = true; save() }} />
      </label>
      <label>{tr('detail.finishDate')}
        <input type="text" class="due-in" placeholder={tr('detail.finishPlaceholder')} readonly={!!saving} bind:value={finishDate}
          onchange={() => { dirty = true; save() }} />
      </label>
      <label>{tr('detail.priority')}
        <select bind:value={priority} onchange={() => { dirty = true; save() }}>
          <option value={0}>{tr('detail.prio.low')}</option>
          <option value={1}>{tr('detail.prio.normal')}</option>
          <option value={2}>{tr('detail.prio.high')}</option>
        </select>
      </label>
      <label>{tr('detail.list')}
        <select value={detail.task.listId} onchange={moveToList}>
          {#each lists as l}<option value={l.id}>{l.name}</option>{/each}
        </select>
      </label>
    </div>

    <button class="focus-toggle" class:on={detail.task.isFocus} onclick={toggleFocus}>
      {detail.task.isFocus ? tr('detail.focusOn') : tr('detail.focusOff')}
    </button>
    <button class="focus-toggle" class:on={detail.task.isGanttMilestone}
      onclick={async () => { await TaskService.SetGanttMilestone(detail.task.id, !detail.task.isGanttMilestone); await load(detail.task.id); onChanged?.() }}>
      {detail.task.isGanttMilestone ? tr('detail.milestoneOn') : tr('detail.milestoneOff')}
    </button>
    {#if detail.blocked}
      <p class="blocked-note">{tr('detail.blockedNote')}</p>
    {/if}

    <div class="sub-head">
      <span>{tr('detail.dependsOn')}</span>
      <span>
        <input class="dep-in" placeholder={tr('detail.depSearch')} bind:value={depQuery}
          oninput={async () => {
            if (depQuery.trim().length < 2) { depHits = []; return }
            const r = await TaskService.Search(depQuery)
            depHits = r.filter(x => x.task.id !== detail.task.id
              && !x.task.completedAt
              && !detail.dependsOn?.some(d => d.id === x.task.id)).slice(0, 5)
          }} />
      </span>
    </div>
    {#if depHits.length}
      <div class="dep-hits">
        {#each depHits as h (h.task.id)}
          <button class="dep-hit" onclick={async () => {
            try { await TaskService.AddDependency(detail.task.id, h.task.id) }
            catch { err = tr('detail.depCycle'); return }
            depQuery = ''; depHits = []
            await load(detail.task.id); onChanged?.()
          }}>+ {h.task.title} <em>{h.listName}</em></button>
        {/each}
      </div>
    {/if}
    {#if detail.dependsOn?.length}
      <div class="dep-list">
        {#each detail.dependsOn as d (d.id)}
          <div class="dep-row" class:dep-done={d.completedAt}>
            <button class="dep-title" onclick={() => onNavigate(d.id)}>{d.title}</button>
            {#if d.completedAt}<span class="dep-ok">✓</span>
            {:else}<span class="dep-open">•</span>{/if}
            <button class="mini-x" title={tr('detail.depRemove')}
              onclick={async () => { await TaskService.RemoveDependency(detail.task.id, d.id); await load(detail.task.id); onChanged?.() }}>×</button>
          </div>
        {/each}
      </div>
    {/if}

    <div class="sub-head">
      <span>{tr('detail.subtasks')}
        {#if detail.children.length + detail.completed.length > 0}
          <em>{tr('detail.doneOf', { done: detail.completed.length, total: detail.children.length + detail.completed.length })}</em>
        {/if}
      </span>
      <span>
        {#if detail.children.length + detail.completed.length > 0}
          <button class="mini" onclick={() => onBoard?.(detail.task.id, detail.task.title)}>{tr('detail.subboard')}</button>
        {/if}
        <button class="mini" onclick={() => { breakingDown = true; stepsText = '' }}>{tr('detail.breakdown')}</button>
        <button class="mini" onclick={() => addingSub = true}>{tr('detail.add')}</button>
      </span>
    </div>

    {#if breakingDown}
      <div class="breakdown">
        <p class="hint">{tr('detail.breakdownHint')}</p>
        <textarea class="steps-in" rows="5" bind:value={stepsText} use:focus
          placeholder={tr('detail.stepsPlaceholder')}></textarea>
        <div class="bd-actions">
          <button class="save" onclick={saveBreakdown}>{tr('detail.addSteps')}</button>
          <button class="mini" onclick={() => breakingDown = false}>{tr('detail.cancel')}</button>
        </div>
      </div>
    {/if}

    <div class="subs">
      {#each detail.children as c (c.id)}
        <div class="sub-row">
          <input type="checkbox" onchange={() => completeChild(c)} />
          <button class="sub-title" onclick={() => onNavigate(c.id)}>{c.title}</button>
          {#if c.dueDate}<span class="due">{c.dueDate}</span>{/if}
        </div>
      {/each}

      {#if addingSub}
        <input class="add-input" placeholder={tr('detail.subtaskName')} bind:value={newSub} use:focus
          onkeydown={(e) => { if (e.key === 'Enter') addSub(); if (e.key === 'Escape') { addingSub=false; newSub='' } }}
          onblur={() => { if (!newSub.trim()) addingSub = false }} />
      {/if}

      {#if detail.completed.length}
        <button class="done-toggle" onclick={() => showCompleted = !showCompleted}>
          {showCompleted ? '▾' : '▸'} {tr('detail.completedSection', { n: detail.completed.length })}
        </button>
        {#if showCompleted}
          {#each detail.completed as c (c.id)}
            <div class="sub-row done">
              <input type="checkbox" checked onchange={() => reopenChild(c)} />
              <button class="sub-title done" onclick={() => onNavigate(c.id)}>{c.title}</button>
            </div>
          {/each}
        {/if}
      {/if}
    </div>

    <div class="meta">
      {#if detail.task.archivedAt}<div class="arch-line">{tr('detail.archivedAt', { ts: fmt(detail.task.archivedAt) })}</div>{/if}
      {#if detail.task.archivePinned}<div>{tr('archive.pinned')}</div>{/if}
      {#if detail.task.completedAt}<div>{tr('detail.completedAt', { ts: fmt(detail.task.completedAt) })}</div>{/if}
      <div>{tr('detail.createdAt', { ts: fmt(detail.task.createdAt) })}</div>
    </div>

    <div class="actions">
      {#if detail.task.archivedAt}
        <button class="ghost" onclick={restoreArchive}>{tr('archive.restore')}</button>
      {/if}
      <button class="danger" onclick={del}>{tr('detail.delete')}</button>
    </div>
  </div>
</div>
{:else}
  <div class="panel" aria-busy={!err}>
    <div class="crumbs"><button class="close" onclick={onClose} title={tr('common.close')}>×</button></div>
    <div class="body">
      <p role="status">{err || tr('tabs.loading')}</p>
      {#if err && savedDraft}<textarea readonly aria-label={tr('tabs.recoverDraft')} value={JSON.stringify(savedDraft, null, 2)} rows="12"></textarea>{/if}
    </div>
  </div>
{/if}

<style>
  .panel {
    width: 340px; flex-shrink: 0; height: 100%; overflow-y: auto;
    border-left: 1px solid var(--line); background: var(--card);
    display: flex; flex-direction: column;
  }
  .crumbs {
    display: flex; align-items: center; flex-wrap: wrap; gap: 4px;
    padding: 10px 12px; border-bottom: 1px solid var(--line);
    font-size: 12px; color: var(--mute);
  }
  .close {
    margin-right: 4px; border: 0; background: none; font-size: 16px;
    cursor: pointer; color: var(--mute);
  }
  .crumb { border: 0; background: none; cursor: pointer; color: var(--accent); font-size: 12px; padding: 0; }
  .sep { color: var(--line); }
  .body { padding: 14px; display: flex; flex-direction: column; gap: 12px; }
  .err { background: var(--danger-err-bg); border: 1px solid var(--danger-err-line); color: var(--danger-err-text); padding: 6px 10px; border-radius: 6px; font-size: 12px; }
  .title-row { display: flex; align-items: center; gap: 8px; }
  .title-in {
    flex: 1; font-size: 15px; font-weight: 600; border: 1px solid transparent;
    border-radius: 5px; padding: 4px 6px; background: transparent;
  }
  .title-in:hover, .title-in:focus { border-color: var(--line); background: var(--card); outline: none; }
  .title-in.done { text-decoration: line-through; color: var(--mute); }
  .desc {
    width: 100%; resize: vertical; border: 1px solid var(--line);
    border-radius: 6px; padding: 6px 8px; font-size: 13px; font-family: inherit;
  }
  .fields { display: flex; flex-direction: column; gap: 8px; }
  .fields label { display: flex; align-items: center; justify-content: space-between; font-size: 12px; color: var(--mute); }
  .fields input, .fields select { border: 1px solid var(--line); border-radius: 5px; padding: 3px 6px; font-size: 12.5px; background: var(--card); }
  .due-wrap { display: flex; gap: 4px; align-items: center; }
  .due-wrap .due-in { width: 110px; }
  .post {
    border: 1px solid var(--line); background: none; border-radius: 4px;
    font-size: 10.5px; padding: 3px 5px; cursor: pointer; color: var(--mute);
  }
  .post:hover { border-color: var(--accent); color: var(--accent); }
  .sub-head { display: flex; justify-content: space-between; align-items: center; font-size: 12px; text-transform: uppercase; letter-spacing: .5px; color: var(--mute); }
  .sub-head em { font-style: normal; text-transform: none; letter-spacing: 0; }
  .subs { display: flex; flex-direction: column; gap: 2px; }
  .sub-row { display: flex; align-items: center; gap: 7px; padding: 3px 2px; border-radius: 4px; }
  .sub-row:hover { background: var(--panel); }
  .sub-title { flex: 1; text-align: left; border: 0; background: none; cursor: pointer; font-size: 13px; padding: 0; }
  .sub-title.done { text-decoration: line-through; color: var(--mute); }
  .due { font-size: 11px; color: var(--mute); }
  .add-input { padding: 4px 8px; border: 1px solid var(--accent); border-radius: 5px; font-size: 13px; outline: none; }
  .done-toggle { align-self: flex-start; border: 0; background: none; color: var(--mute); font-size: 12px; cursor: pointer; padding: 4px 0; }
  .meta { font-size: 11px; color: var(--mute); display: flex; flex-direction: column; gap: 2px; }
  .actions { border-top: 1px solid var(--line); padding-top: 12px; display: flex; gap: 8px; }
  .arch-line { color: var(--accent); }
  .ghost { border: 1px solid var(--line); background: none; color: var(--ink); padding: 5px 12px; border-radius: 5px; cursor: pointer; }
  .ghost:hover { border-color: var(--accent); color: var(--accent); }
  .blocked-note { font-size: 12.5px; color: var(--mute); margin: 4px 0 0; }
  .dep-in { width: 170px; border: 1px solid var(--line); border-radius: 5px; padding: 3px 7px; font-size: 12px; background: var(--card); color: var(--ink); }
  .dep-hits { display: flex; flex-direction: column; gap: 2px; margin-bottom: 6px; }
  .dep-hit { text-align: left; border: 1px solid var(--line); border-radius: 5px; background: var(--card); padding: 5px 8px; font-size: 12.5px; cursor: pointer; color: var(--ink); }
  .dep-hit:hover { border-color: var(--accent); }
  .dep-hit em { color: var(--mute); font-style: normal; font-size: 11px; }
  .dep-list { display: flex; flex-direction: column; gap: 2px; }
  .dep-row { display: flex; align-items: center; gap: 6px; padding: 3px 0; }
  .dep-title { flex: 1; text-align: left; border: 0; background: none; font-size: 13px; color: var(--ink); cursor: pointer; }
  .dep-title:hover { color: var(--accent); }
  .dep-done .dep-title { text-decoration: line-through; color: var(--mute); }
  .dep-ok { color: var(--ok, #4a7a4a); font-size: 12px; }
  .dep-open { color: var(--mute); font-size: 12px; }
  .danger { border: 1px solid var(--danger-line); background: var(--danger-bg); color: var(--danger); padding: 5px 12px; border-radius: 5px; cursor: pointer; }
  .mini { border: 0; background: none; color: var(--accent); cursor: pointer; font-size: 12px; }
  .focus-toggle {
    align-self: flex-start; border: 1px solid var(--line); background: var(--card);
    border-radius: 999px; padding: 4px 14px; font-size: 12.5px; cursor: pointer; color: var(--mute);
  }
  .focus-toggle:hover { border-color: var(--accent); color: var(--accent); }
  .focus-toggle.on { background: var(--accent-soft); border-color: var(--accent); color: var(--accent); font-weight: 600; }
  .breakdown { display: flex; flex-direction: column; gap: 6px; padding: 8px; border: 1px solid var(--line); border-radius: 6px; background: var(--panel); }
  .breakdown .hint { margin: 0; font-size: 12px; color: var(--mute); }
  .steps-in {
    width: 100%; resize: vertical; border: 1px solid var(--line); border-radius: 5px;
    padding: 6px 8px; font-size: 13px; font-family: inherit; background: var(--card);
  }
  .bd-actions { display: flex; align-items: center; gap: 8px; }
  .bd-actions .save {
    background: var(--accent); color: var(--accent-ink); border: 0; border-radius: 5px;
    padding: 5px 14px; font-size: 12.5px; cursor: pointer;
  }
</style>
