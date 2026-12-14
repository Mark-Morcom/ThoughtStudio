<script>
  import { untrack } from 'svelte'
  import { TaskService } from './api.js'
  import { t as tr } from '../i18n/index.svelte.js'
  import { askConfirm } from './confirm.svelte.js'
  import { focus } from './focus.js'

  let {
    savedState = {}, onState = () => {},
    revision = 0,
    listID = '',        // 0 = combined
    parentID = '',      // >0 = subtask board
    title = '',
    onOpen,            // (taskId) => {}
    onBoard,           // (taskId, title) => {} — drill into a card's subtask board
    onBack,            // () => {} — leave a parent board
    onChanged,         // () => {}
    offerUndo,
    capacity = 'normal',
  } = $props()

  const initial = untrack(() => savedState.board ?? {})
  let columns = $state([])
  let err = $state('')
  let editing = $state(initial.editing ?? false)
  let newCol = $state(initial.newCol ?? '')
  let columnDrafts = $state(initial.columnDrafts ?? {})
  let dragTask = $state(null)
  let dropM = $state(null)
  let pendingMove = $state(null)   // {taskId, milestone} awaiting WIP confirm
  let wipLimit = $state(0)
  let wipCount = $state(0)

  let loadVersion = 0
  $effect(() => { revision; capacity; load() })

  async function load() {
    const version = ++loadVersion
    const currentCapacity = capacity
    err = ''
    try {
      const [nextColumns, s, count] = await Promise.all([
        TaskService.Board(listID, parentID), TaskService.Settings(), TaskService.WIPCount(),
      ])
      if (version !== loadVersion) return
      columns = nextColumns
      wipLimit = s.wip_on === '1' ? parseInt(s['wip_' + currentCapacity] || s.wip_limit || '0') || 0 : 0
      wipCount = count
    } catch { if (version === loadVersion) err = tr('board.loadErr') }
  }

  function wipOf(m) { return m.tasks?.filter(t => !t.completedAt).length ?? 0 }

  // Completed cards fade over their final 24h on the board before the
  // retention window moves them to the archive (task.archiveAt, unix secs).
  function fadeOpacity(t) {
    if (!t.archiveAt) return 1
    const left = t.archiveAt - Date.now() / 1000
    if (left >= 86400) return 1
    const f = Math.max(left, 0) / 86400
    return 0.5 + 0.5 * f
  }

  async function togglePin(t) {
    err = ''
    try { await TaskService.SetArchivePinned(t.id, !t.archivePinned) }
    catch (e) { err = String(e?.message ?? e); return }
    await load()
    onChanged?.()
  }

  async function archiveNow(t) {
    err = ''
    try { await TaskService.ArchiveTask(t.id) }
    catch (e) { err = String(e?.message ?? e); return }
    await load()
    onChanged?.()
  }

  async function moveTo(t, m) {
    if (m.isWip && wipLimit > 0 && !m.isDone) {
      const over = wipCount + 1 > wipLimit && t.milestoneId !== m.id
      if (over) { pendingMove = { task: t, milestone: m }; return }
    }
    await doMove(t, m)
  }

  async function doMove(t, m) {
    pendingMove = null
    err = ''
    try { await TaskService.SetMilestone(t.id, m.id) }
    catch { err = tr('board.blocked'); return }
    await load()
    onChanged?.()
  }

  async function complete(t) {
    try { await TaskService.CompleteTask(t.id) }
    catch { err = tr('board.blocked'); return }
    offerUndo?.(tr('completed.done'), async () => { await TaskService.ReopenTask(t.id); load() })
    await load()
    onChanged?.()
  }

  // ---- quick add per column ----
  let addingCol = $state(initial.addingCol ?? null)
  let newTask = $state(initial.newTask ?? '')
  let creating = $state(false)
  $effect(() => {
    const board = { editing, newCol, addingCol, newTask, columnDrafts: $state.snapshot(columnDrafts) }
    untrack(() => onState({ board }))
  })

  async function addTask(m) {
    const title = newTask.trim()
    if (!title) { addingCol = null; return }
    if (creating) return
    creating = true
    try {
      let created
      if (parentID) {
        const d = await TaskService.Detail(parentID)
        created = await TaskService.CreateTask(d.task.listId, parentID, title)
      } else if (listID) {
        created = await TaskService.CreateTask(listID, null, title)
      } else {
        created = await TaskService.QuickCapture(title) // combined board → Inbox
      }
      addingCol = null
      newTask = ''
      if (created?.id && columns[0] && m.id !== columns[0].id) {
        await TaskService.SetMilestone(created.id, m.id)
      }
      await load()
      onChanged?.()
    } catch { err = tr('board.addErr') }
    finally { creating = false }
  }

  // ---- drag & drop ----
  function dragStart(e, t) {
    dragTask = t
    // WebKit requires setData for the drag to actually initiate.
    e.dataTransfer.setData('text/plain', String(t.id))
    e.dataTransfer.effectAllowed = 'move'
  }
  function dragOver(e, m) {
    if (!dragTask) return
    e.preventDefault()
    e.dataTransfer.dropEffect = 'move'
    dropM = m.id
  }
  async function drop(e, m) {
    e.preventDefault()
    if (dragTask && dragTask.milestoneId !== m.id) await moveTo(dragTask, m)
    dragTask = null; dropM = null
  }

  // ---- column editing ----
  let newColRecorded = $state(false)
  async function addCol() {
    const name = newCol.trim()
    if (!name) return
    try {
      await TaskService.CreateMilestone(name, newColRecorded)
      newCol = ''
      newColRecorded = false
      await load()
    } catch (e) { err = String(e?.message ?? e) }
  }
  async function toggleRecorded(m) {
    err = ''
    try { await TaskService.SetMilestoneRecorded(m.id, !m.isRecorded); await load() }
    catch (e) { err = String(e?.message ?? e) }
  }
  async function renameCol(m, name) {
    const v = name.trim()
    if (!v) return
    try {
      if (v !== m.name) await TaskService.RenameMilestone(m.id, v)
      delete columnDrafts[m.id]
      await load()
    } catch (e) { err = String(e?.message ?? e) }
  }
  async function swap(i, j) {
    if (j < 0 || j >= columns.length) return
    const ids = columns.map(c => c.id)
    ;[ids[i], ids[j]] = [ids[j], ids[i]]
    err = ''
    try { await TaskService.ReorderMilestones(ids) }
    catch (e) { err = String(e?.message ?? e); return }
    await load()
  }
  async function delCol(m) {
    if (!await askConfirm(tr('board.delConfirm', { name: m.name }))) return
    err = ''
    try { await TaskService.DeleteMilestone(m.id) }
    catch (e) { err = String(e?.message ?? e); return }
    await load()
    onChanged?.()
  }

  function fmtDue(d) { return d ? d.split(' ')[0].slice(5) : '' }
</script>

<div class="board-wrap">
  <div class="board-top">
    {#if parentID}
      <button class="mini" onclick={() => onBack?.()}>← {tr('board.back')}</button>
    {/if}
    <h1>{title || tr('board.title')}</h1>
    <button class="mini" onclick={() => editing = !editing}>
      {editing ? tr('board.doneCols') : tr('board.editCols')}
    </button>
  </div>
  {#if err}<p class="err">{err}</p>{/if}
  {#if pendingMove}
    <div class="wip-warn">
      <span>{tr('board.wipWarn', { limit: wipLimit })}</span>
      <button class="mini" onclick={() => doMove(pendingMove.task, pendingMove.milestone)}>
        {tr('board.wipMove')}
      </button>
      <button class="mini" onclick={() => pendingMove = null}>{tr('common.close')}</button>
    </div>
  {/if}

  <div class="board">
    {#each columns as m, i (m.id)}
      <section class="col" class:over={dropM === m.id} class:done-col={m.isDone}
        aria-label={m.name}
        ondragover={(e) => dragOver(e, m)} ondrop={(e) => drop(e, m)}
        ondragleave={() => { if (dropM === m.id) dropM = null }}>
        <header>
          {#if editing}
            <input class="col-name" value={columnDrafts[m.id] ?? m.name}
              oninput={(e) => columnDrafts[m.id] = e.target.value} onchange={(e) => renameCol(m, e.target.value)} />
            <span class="col-tools">
              {#if !m.isDone}
                <input type="checkbox" class="rec-check" title={tr('board.recordTime')} aria-label={tr('board.recordTime')}
                  checked={m.isRecorded} onchange={() => toggleRecorded(m)} />
              {/if}
              <button class="tool" onclick={() => swap(i, i - 1)} disabled={i === 0}>←</button>
              <button class="tool" onclick={() => swap(i, i + 1)} disabled={i === columns.length - 1}>→</button>
              {#if columns.length > 1}
                <button class="tool danger" onclick={() => delCol(m)}>×</button>
              {/if}
            </span>
          {:else}
            <h3>{m.name}</h3>
            <span class="count">
              {m.isWip && wipLimit ? `${wipOf(m)}/${wipLimit}` : (m.tasks?.length ?? 0)}
            </span>
          {/if}
        </header>
        <div class="cards">
          {#each m.tasks ?? [] as t (t.id)}
            <article class="card" class:done={t.completedAt} class:dragging={dragTask?.id === t.id} draggable="true"
              style:opacity={fadeOpacity(t)}
              ondragstart={(e) => dragStart(e, t)} ondragend={() => { dragTask = null; dropM = null }}>
              <button class="card-title" onclick={() => onOpen?.(t.id)}>{t.title}</button>
              <div class="card-meta">
                {#if t.dueDate}<span class="chip" class:overdue={t.dueDate.split(' ')[0] < new Date().toISOString().slice(0,10) && !t.completedAt}>{fmtDue(t.dueDate)}</span>{/if}
                {#if t.archiveAt && t.archiveAt - Date.now()/1000 < 86400}
                  <span class="chip" title={tr('board.archivesAt', { ts: new Date(t.archiveAt*1000).toLocaleString() })}>◷</span>
                {/if}
                {#if t.archivePinned}<span class="chip" title={tr('archive.pinned')}>●</span>{/if}
                {#if t.priority === 2}<span class="chip hi">!</span>{/if}
                {#if t.childCount}<span class="chip">{t.completedChildCount}/{t.childCount}</span>{/if}
              </div>
              {#if t.childTitles?.length}
                <button class="sub-list" onclick={() => onBoard?.(t.id, t.title)}
                  title={tr('board.openSubs')}>
                  {#each t.childTitles.slice(0, 4) as ct}
                    <span class="sub-item">· {ct}</span>
                  {/each}
                  {#if t.childTitles.length > 4}
                    <span class="sub-item more">+{t.childTitles.length - 4} {tr('board.moreSubs')}</span>
                  {/if}
                </button>
              {/if}
              <div class="card-row">
                <select class="move-sel" value={t.milestoneId} title={tr('board.moveTo')}
                  onchange={(e) => moveTo(t, columns.find(c => c.id === +e.target.value))}>
                  {#each columns as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
                </select>
                {#if !t.completedAt}
                  <button class="mini" title={tr('focus.markComplete')} onclick={() => complete(t)}>✓</button>
                {:else}
                  <button class="mini" class:sel={t.archivePinned}
                    title={t.archivePinned ? tr('board.unpinDone') : tr('board.pinDone')}
                    onclick={() => togglePin(t)}>●</button>
                  <button class="mini" title={tr('board.archiveNow')} onclick={() => archiveNow(t)}>⇥</button>
                  <button class="mini" title={tr('completed.restore')}
                    onclick={async () => { err = ''; try { await TaskService.SetMilestone(t.id, columns[0].id) } catch (e) { err = String(e?.message ?? e); return } load(); onChanged?.() }}>↺</button>
                {/if}
              </div>
            </article>
          {/each}
          {#if !(m.tasks?.length)}
            <p class="empty-col">{tr('board.emptyCol')}</p>
          {/if}
        </div>
        {#if !m.isDone}
          <div class="col-add">
            {#if addingCol === m.id}
              <input class="add-input" readonly={creating} aria-busy={creating} placeholder={tr('board.addPlaceholder')}
                bind:value={newTask} use:focus
                onkeydown={(e) => { if (e.key === 'Enter') addTask(m); if (e.key === 'Escape') { addingCol = null; newTask = '' } }}
                onblur={() => { if (!newTask.trim()) addingCol = null }} />
            {:else}
              <button class="add-btn" onclick={() => { addingCol = m.id; newTask = '' }}>
                {tr('board.add')}
              </button>
            {/if}
          </div>
        {/if}
        {#if editing && i === columns.length - 1}
          <div class="add-col">
            <input placeholder={tr('board.newCol')} bind:value={newCol}
              onkeydown={(e) => e.key === 'Enter' && addCol()} />
            <button class="mini" onclick={addCol}>{tr('board.addCol')}</button>
            <label class="rec-label"><input type="checkbox" bind:checked={newColRecorded} />{tr('board.recordTime')}</label>
          </div>
        {/if}
      </section>
    {/each}
  </div>
</div>

<style>
  .board-wrap { display: flex; flex-direction: column; height: 100%; min-height: 0; }
  .rec-check { width: 14px; height: 14px; margin: 0 2px; cursor: pointer; accent-color: var(--accent); }
  .rec-label { display: flex; align-items: center; gap: 6px; font-size: 11px; color: var(--mute); margin-top: 6px; cursor: pointer; line-height: 1.3; flex-basis: 100%; }
  .rec-label input { accent-color: var(--accent); }
  .board-top { display: flex; align-items: center; gap: 10px; margin-bottom: 8px; }
  .board-top h1 { flex: 1; font-size: 17px; margin: 0; }
  .board {
    flex: 1; display: flex; gap: 12px; overflow-x: auto; min-height: 0; padding-bottom: 10px;
  }
  .col {
    min-width: 220px; width: 240px; flex-shrink: 0; display: flex; flex-direction: column;
    background: color-mix(in srgb, var(--panel) 70%, transparent);
    border: 1px solid var(--line); border-radius: 8px;
  }
  .col.over { border-color: var(--accent); background: var(--accent-soft); }
  .col.done-col { opacity: .85; }
  .col header {
    display: flex; align-items: center; gap: 6px; padding: 8px 10px;
    border-bottom: 1px solid var(--line);
  }
  .col h3 { flex: 1; font-size: 12px; margin: 0; text-transform: uppercase; letter-spacing: .4px; color: var(--mute); }
  .count { font-size: 11px; color: var(--mute); }
  .col-name { flex: 1; font-size: 12.5px; padding: 3px 6px; border: 1px solid var(--line); border-radius: 4px; background: var(--card); color: var(--ink); min-width: 0; }
  .col-tools { display: flex; gap: 2px; }
  .tool { border: 0; background: none; color: var(--mute); cursor: pointer; font-size: 12px; padding: 2px 4px; }
  .tool:hover { color: var(--accent); }
  .tool.danger:hover { color: var(--danger); }
  .tool:disabled { opacity: .3; cursor: default; }
  .cards { flex: 1; overflow-y: auto; padding: 8px; display: flex; flex-direction: column; gap: 6px; }
  .card {
    background: var(--card); border: 1px solid var(--line); border-radius: 7px;
    padding: 8px 10px; cursor: grab;
    transition: opacity .12s, transform .12s;
  }
  .card:active { cursor: grabbing; }
  .card.dragging { opacity: .4; transform: scale(.98); }
  .card.done { opacity: .6; }
  .card-title {
    border: 0; background: none; padding: 0; text-align: left; width: 100%;
    font-size: 13.5px; color: var(--ink); cursor: pointer;
  }
  .card.done .card-title { text-decoration: line-through; }
  .card-title:hover { color: var(--accent); }
  .card-meta { display: flex; gap: 5px; margin-top: 6px; flex-wrap: wrap; }
  .chip { font-size: 10.5px; color: var(--mute); border: 1px solid var(--line); border-radius: 999px; padding: 1px 7px; }
  .chip.hi { color: var(--danger); border-color: var(--danger-line); font-weight: 700; }
  .chip.overdue { color: var(--danger); border-color: var(--danger-line); }
  .sub-list {
    display: flex; flex-direction: column; gap: 2px; width: 100%; margin-top: 7px;
    padding: 6px 8px; border: 1px dashed var(--dash-line); border-radius: 5px;
    background: none; cursor: pointer; text-align: left;
  }
  .sub-list:hover { border-color: var(--accent); background: var(--accent-soft); }
  .sub-item { font-size: 11.5px; color: var(--mute); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .sub-item.more { color: var(--accent); }
  .card-row { display: flex; gap: 6px; margin-top: 7px; align-items: center; }
  .move-sel {
    flex: 1; font-size: 11px; border: 1px solid var(--line); border-radius: 4px;
    background: var(--card); color: var(--mute); padding: 2px 4px; min-width: 0;
  }
  .mini { border: 1px solid var(--line); background: var(--card); border-radius: 4px; padding: 3px 9px; font-size: 11.5px; cursor: pointer; color: var(--mute); }
  .mini:hover { border-color: var(--accent); color: var(--accent); }
  .mini.sel { color: var(--accent); border-color: var(--accent); }
  .empty-col { font-size: 11.5px; color: var(--mute); text-align: center; margin: 12px 0; }
  .err { color: var(--danger); font-size: 13px; margin: 6px 0; }
  .wip-warn {
    display: flex; align-items: center; gap: 8px; margin-bottom: 8px;
    border: 1px solid var(--line); border-radius: 6px; padding: 7px 10px;
    background: var(--accent-soft); font-size: 12.5px;
  }
  .col-add { padding: 6px 8px 8px; }
  .add-btn {
    width: 100%; text-align: left; border: 0; background: none; padding: 6px 8px;
    font-size: 12px; color: var(--mute); cursor: pointer; border-radius: 5px;
  }
  .add-btn:hover { background: var(--hover); color: var(--accent); }
  .add-input {
    width: 100%; border: 1px solid var(--accent); border-radius: 5px;
    padding: 6px 8px; font-size: 13px; background: var(--card); color: var(--ink);
  }
  .add-col { display: flex; flex-wrap: wrap; gap: 4px; padding: 8px; border-top: 1px solid var(--line); }
  .add-col input { flex: 1; font-size: 12px; border: 1px solid var(--line); border-radius: 4px; padding: 4px 6px; background: var(--card); color: var(--ink); min-width: 0; }
</style>
