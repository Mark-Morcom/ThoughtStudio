<script>
  import { TaskService, BackupService, NotificationService } from '../lib/api.js'
  import SearchBox from '../lib/SearchBox.svelte'
  import Sidebar from '../lib/Sidebar.svelte'
  import TaskList from '../lib/TaskList.svelte'
  import DetailPanel from '../lib/DetailPanel.svelte'
  import FocusMode from '../lib/FocusMode.svelte'
  import ActivityBar from '../lib/ActivityBar.svelte'
  import EditorHost from '../lib/EditorHost.svelte'
  import { activityFor } from '../lib/shell-state.js'
  import { newEditor, parseEditorSession, hasEditorDraft } from '../lib/editor-state.js'
  import EnvironmentControls from '../lib/EnvironmentControls.svelte'
  import { awaitServiceIdle } from '../lib/service-lifecycle.js'
  import { askConfirm } from '../lib/confirm.svelte.js'
  import { onMount, tick } from 'svelte'
  import { t as tr, setLocale, locales } from '../i18n/index.svelte.js'
  import { focus } from '../lib/focus.js'
  import ExperienceSwitcher from '../lib/ExperienceSwitcher.svelte'

  let { experience = 'studio', onSwitchExperience = () => {}, experienceBusy = false } = $props()

  const initialEditor = newEditor('home')
  let editors = $state([initialEditor])
  let activeId = $state(initialEditor.id)
  const activeEditor = $derived(editors.find(editor => editor.id === activeId))
  let inspector = $state(null)
  let navigationBusy = false
  let activationClock = 0
  let view = $state('home')
  let timelineMode = $state('planned')
  let sidebarVisible = $state(true)
  let sidebarWidth = $state(240)
  let sessionReady = $state(false)
  let sessionBlocked = $state(false)
  let sessionError = $state('')
  let sessionRevision = 0
  let saveQueue = Promise.resolve()
  let saveQueued = false
  let latestSave = null
  let environmentId = $state('everything')
  let environments = $state([])
  let environmentBusy = $state(false)
  let sessionLoadFailed = false
  const activity = $derived(activityFor(view, timelineMode))
  let focusMode = $state(false)
  let lists = $state([])
  let selectedListID = $state(null)

  let detailID = $state(null)

  // dashboard
  let todayTasks = $state([])
  let overdueTasks = $state([])

  // all tasks
  let allTasks = $state([])

  // completed
  let archived = $state([])

  // search
  let query = $state('')
  let searchBox = $state()
  let results = $state(null)

  // dashboard quick add
  let newListName = $state('')
  let addingList = $state(false)

  async function quickAddList() {
    const name = newListName.trim()
    if (!name) { addingList = false; return }
    const l = await TaskService.CreateList(name, '')
    newListName = ''; addingList = false
    await refresh()
    selectList(l)
  }

  // settings
  let dbPath = $state('')
  let msg = $state('')
  let appSettings = $state({})
  let appVersion = $state('')

  async function loadSettings() {
    appSettings = await TaskService.Settings()
    applyTextSize(appSettings.text_size || 'default')
    applyDensity(appSettings.density || 'default')
    applyWall(appSettings.wall || 'none')
    applyLocale(appSettings.language || 'default')
  }

  function applyTextSize(v) {
    if (v === 'default') document.documentElement.removeAttribute('data-textsize')
    else document.documentElement.setAttribute('data-textsize', v)
  }
  function applyLocale(v) {
    setLocale(v === 'default' ? (navigator.language || 'en').slice(0, 2) : v)
  }
  function applyDensity(v) {
    if (v === 'default') document.documentElement.removeAttribute('data-density')
    else document.documentElement.setAttribute('data-density', v)
  }
  const walls = ['none', 'sunset', 'ocean', 'forest', 'dusk', 'dawn']
  function applyWall(v) {
    if (v === 'none' || v === 'default') document.documentElement.removeAttribute('data-wall')
    else document.documentElement.setAttribute('data-wall', v)
  }

  async function setPref(key, value) {
    appSettings = { ...appSettings, [key]: value }
    await TaskService.SetSetting(key, value)
    if (key === 'text_size') applyTextSize(value)
    if (key === 'density') applyDensity(value)
    if (key === 'wall') applyWall(value)
    if (key === 'language') applyLocale(value)
  }

  // Keyboard: Escape backs out of whatever is open; single letters
  // switch views when not typing in a field.
  function onKey(e) {
    if (!sessionReady || environmentBusy) return
    if (focusMode) {
      if (e.key === 'Escape' || ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'w')) { e.preventDefault(); exitFocus() }
      return
    }
    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 'b') {
      e.preventDefault()
      toggleSidebar()
      return
    }
    if ((e.ctrlKey || e.metaKey) && !e.altKey) {
    }
    if (e.key === 'Escape') {
      if (focusMode) { focusMode = false; refresh(); return }
      if (detailID) { closeDetail(); return }
      return
    }
    if (e.ctrlKey || e.metaKey || e.altKey) return
    const tag = e.target?.tagName
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || e.target?.isContentEditable) return
    const nav = { h: 'home', t: 'today', b: 'board', c: 'calendar', g: 'gantt', l: 'all' }
    if (e.key === '/') { e.preventDefault(); searchBox?.focus(); return }
    if (e.key === 'f') { navigate('focus'); return }
    if (nav[e.key] && view !== nav[e.key]) navigate(nav[e.key])
  }

  // Gentle in-app break reminder (optional, user-configured, dismissible).
  let breakMsg = $state(false)
  let breakTimer = null
  function armBreakReminder() {
    clearInterval(breakTimer)
    breakTimer = null
    if (appSettings.break_enabled !== '1') return
    const mins = parseInt(appSettings.break_interval_min || '45') || 45
    breakTimer = setInterval(async () => {
      if (focusMode && appSettings.break_in_focus !== '1') return
      if (appSettings.notify_native === '1') {
        try {
          await NotificationService.SendNotification({
            id: 'thoughtcompass-break', title: 'Thought Studio', body: tr('prompt.break'),
          })
          return
        } catch { /* fall back to in-app toast */ }
      }
      breakMsg = true
    }, mins * 60000)
  }
  function postponeBreak() {
    breakMsg = false
    if (breakTimer) { clearInterval(breakTimer); armBreakReminder() }
  }
  $effect(() => { armBreakReminder(); return () => clearInterval(breakTimer) })

  let refreshKey = $state(0) // bump to request data reloads
  // Board scope: null = combined, {listID} = list board, {parentID,title} = parent board.
  // boardStack remembers scopes when drilling into subtask boards.
  let boardScope = $state(null)
  let boardStack = $state([])
  function openBoard(scope) {
    if (view === 'board') boardStack = [...boardStack, boardScope]
    else boardStack = [null]
    boardScope = scope
  }
  function boardBack() {
    boardScope = boardStack[boardStack.length - 1] ?? null
    boardStack = boardStack.slice(0, -1)
  }

  async function refreshLists() {
    lists = await TaskService.Lists()
  }

  async function refresh() {
    await refreshLists()
    refreshKey++
    if (view === 'dashboard') await loadDashboard()
    if (view === 'all') allTasks = await TaskService.AllTasks()
    if (view === 'completed') await loadArchive()
    if (view === 'search' && query.trim()) await doSearch()
    if (view === 'today') await loadToday()
    if (detailID) { /* panel reloads itself via $effect */ }
  }

  async function loadDashboard() {
    todayTasks = await TaskService.TodayTasks()
    overdueTasks = await TaskService.OverdueTasks()
  }
  async function loadToday() {
    todayTasks = await TaskService.TodayTasks()
    overdueTasks = await TaskService.OverdueTasks()
  }

  async function loadView(v) {
    if (v === 'activity') { timelineMode = 'activity'; v = 'gantt' }
    else if (v === 'gantt') timelineMode = 'planned'
    if (v === 'board' && !boardScope) boardStack = [] // combined board by default
    view = v
    TaskService.SetSetting('last_view', v)
    if (v === 'dashboard') await loadDashboard()
    if (v === 'all') allTasks = await TaskService.AllTasks()
    if (v === 'completed') await loadArchive()
    if (v === 'today') await loadToday()
    if (v === 'settings') { dbPath = await BackupService.DatabasePath(); await loadSettings(); appVersion = await TaskService.Version() }
    if (v === 'search') { results = null; await doSearch() }
    if (v === 'focus') { focusMode = true; view = 'home' }
  }

  async function selectList(l) {
    await openEditor('list', l.id)
    TaskService.SetSetting('last_list', String(l.id))
  }

  function currentContext() {
    return { ...activeEditor?.context, boardScope, boardStack, query, newListName, addingList, detailID }
  }
  function captureActive() {
    if (!activeEditor) return
    activeEditor.mode = timelineMode
    activeEditor.context = currentContext()
  }
  async function prepareNavigation(environmentTransition = false) {
    if (navigationBusy || !sessionReady || (environmentBusy && !environmentTransition)) return false
    navigationBusy = true
    try {
      if (inspector && !await inspector.prepareToLeave(true)) return false
      await awaitServiceIdle()
      captureActive()
      if (!environmentTransition) detailID = null
      return true
    } finally { navigationBusy = false }
  }
  async function activateEditor(id, prepared = false, loadData = true) {
    if (id === activeId && !prepared) return true
    const editor = editors.find(e => e.id === id)
    if (!editor || (!prepared && !await prepareNavigation())) return false
    activeId = id
    activationClock = Math.max(activationClock + 1, Date.now())
    editor.lastUsed = activationClock
    timelineMode = editor.mode
    selectedListID = editor.listID || null
    const context = editor.context
    detailID = context.inspector?.taskId ?? context.detailID ?? null
    boardScope = context.boardScope ?? null
    boardStack = context.boardStack ?? []
    query = context.query ?? ''
    newListName = context.newListName ?? ''
    addingList = context.addingList ?? false
    if (loadData) await loadView(editor.kind === 'gantt' && editor.mode === 'activity' ? 'activity' : editor.kind)
    else view = editor.kind
    // Reactivated editors keep their UI state but must see fresh data —
    // in the single-tool memory model nothing remounts, so the data
    // reload that unmounting used to imply has to be explicit.
    refreshKey++
    // Navigating to another editor is a decision to leave focus mode —
    // the chrome stays visible, so using it must release the mode.
    if (focusMode) focusMode = false
    await tick()
    const main = document.getElementById('main-editor')
    if (main) { main.scrollTop = context.scrollTop || 0; main.scrollLeft = context.scrollLeft || 0 }
    return true
  }
  async function openEditor(kind, listID = '', scope = null) {
    const mode = kind === 'activity' ? 'activity' : 'planned'
    if (kind === 'activity') kind = 'gantt'
    const existing = editors.filter(e => e.kind === kind && e.listID === listID && (kind !== 'gantt' || e.mode === mode)
      && (kind !== 'board' || ((e.context.boardScope?.listID ?? "") === (scope?.listID ?? "") && (e.context.boardScope?.parentID ?? "") === (scope?.parentID ?? ""))))
      .sort((a, b) => (b.lastUsed ?? 0) - (a.lastUsed ?? 0))[0]
    if (existing?.id === activeId) { refreshKey++; return true }  // explicit navigation always refreshes data
    if (!await prepareNavigation()) return false
    if (existing) return activateEditor(existing.id, true)
    if (editors.length >= 64) {
      // Editors are memory in the single-tool model — never closable — so a
      // hard refusal would be a permanent dead-end. Evict the least-recently
      // used inactive editor without unsaved work; its state is restorable
      // navigation context, not data. If everything holds a draft, exceed
      // the soft cap rather than destroy input.
      const evictable = editors
        .filter(e => e.id !== activeId && !hasEditorDraft(e.context))
        .sort((a, b) => (a.lastUsed ?? 0) - (b.lastUsed ?? 0))
      if (evictable.length) editors = editors.filter(e => e.id !== evictable[0].id)
    }
    const editor = newEditor(kind, listID, mode)
    if (scope) editor.context.boardScope = scope
    editors = [...editors, editor]
    return activateEditor(editor.id, true)
  }
  async function navigateActivity(kind) {
    const mode = kind === 'activity' ? 'activity' : 'planned'
    const normalized = kind === 'activity' ? 'gantt' : kind
    const family = normalized === 'all' ? ['all', 'list', 'search', 'completed', 'dashboard'] : [normalized]
    const recent = editors.filter(editor => family.includes(editor.kind) && (normalized !== 'gantt' || editor.mode === mode))
      .sort((a, b) => (b.lastUsed ?? 0) - (a.lastUsed ?? 0))[0]
    return recent ? activateEditor(recent.id) : openEditor(kind)
  }
  async function navigate(kind) {
    if (kind === 'focus') { if (await prepareNavigation()) focusMode = true; return }
    return openEditor(kind)
  }

  async function openDetail(id) {
    if (inspector && !await inspector.prepareToLeave()) return
    if (typeof id === 'string' && id) detailID = id
  }
  async function closeDetail() {
    if (inspector && !await inspector.prepareToLeave()) return false
    detailID = null
    return true
  }

  // Detail panel navigation: taskId to drill, 'list:<id>' to jump to a list.
  async function panelNavigate(target) {
    if (typeof target === 'string' && target.startsWith('list:')) {
      const lid = +target.slice(5)
      const l = lists.find(x => x.id === lid)
      if (l) await selectList(l)
      return
    }
    await openDetail(target)
  }

  async function doSearch() {
    if (!query.trim()) { results = null; return }
    results = await TaskService.Search(query)
  }

  // ---- archive view state ----
  let archQuery = $state('')
  let archRange = $state('all')
  let archFrom = $state('')
  let archTo = $state('')
  let weekCompleted = $state(0)

  async function loadArchive() {
    archived = await TaskService.Archived()
    const weekStart = Math.floor(Date.now() / 1000) - 7 * 86400
    weekCompleted = await TaskService.CompletedSince(weekStart).catch(() => 0)
  }

  function archCutoff() {
    const day = 86400
    const nowSec = Math.floor(Date.now() / 1000)
    switch (archRange) {
      case 'today': { const d = new Date(); d.setHours(0, 0, 0, 0); return Math.floor(d.getTime() / 1000) }
      case 'week': return nowSec - 7 * day
      case 'month': return nowSec - 30 * day
      case 'year': return nowSec - 365 * day
      case 'custom': return archFrom ? Math.floor(new Date(archFrom).getTime() / 1000) : 0
      default: return 0
    }
  }

  let filteredArchived = $derived(archived.filter(t => {
    if (archQuery.trim() && !t.title.toLowerCase().includes(archQuery.trim().toLowerCase())) return false
    const since = archCutoff()
    if (since && (t.completedAt ?? 0) < since) return false
    if (archRange === 'custom' && archTo && (t.completedAt ?? 0) > Math.floor(new Date(archTo).getTime() / 1000) + 86399) return false
    return true
  }))

  async function restoreFromArchive(t) {
    await TaskService.UnarchiveTask(t.id)
    await refresh()
  }

  async function reopenArchived(t) {
    await TaskService.ReopenTask(t.id)
    await refresh()
  }

  async function backup() {
    msg = ''
    try {
      const path = await BackupService.CreateBackup()
      if (path) msg = tr('settings.backupDone', { path })
    } catch (e) { msg = String(e?.message ?? e) }
  }
  async function restore() {
    msg = ''
    if (!await prepareNavigation()) return
    await tick()
    const wasReady = sessionReady
    sessionReady = false
    await drainSessionWrites()
    try {
      const path = await BackupService.RestoreBackup()
      if (path) {
        detailID = null
        clearTimeout(undoTimer)
        undo = null
        boardScope = null
        boardStack = []
        selectedListID = null
        allTasks = []
        archived = []
        query = ''
        results = null
        await initialiseShell()
        await refresh()
        msg = tr('settings.restored', { path })
      }
    } catch (e) { msg = String(e?.message ?? e) }
    finally { sessionReady = wasReady }
  }

  const selectedList = $derived(lists.find(l => l.id === selectedListID))
  const allByList = $derived(() => {
    const m = new Map()
    for (const l of lists) m.set(l.id, { list: l, roots: [] })
    for (const t of allTasks) {
      if (!t.parentId) m.get(t.listId)?.roots.push(t)
    }
    return [...m.values()].filter(g => g.roots.length)
  })

  // Undo: a short window to reverse the last complete/delete.
  let undo = $state(null)   // { label, fn }
  let undoTimer = null
  let errMsg = $state('')
  let errTimer = null
  function notifyError(msg) {
    clearTimeout(errTimer)
    errMsg = msg
    errTimer = setTimeout(() => errMsg = '', 6000)
  }
  function offerUndo(label, fn) {
    clearTimeout(undoTimer)
    undo = { label, fn }
    undoTimer = setTimeout(() => undo = null, 9000)
  }
  async function doUndo() {
    clearTimeout(undoTimer)
    const fn = undo?.fn
    undo = null
    if (fn) { await fn(); await refresh() }
  }

  async function enterFocus(taskId) {
    if (!await prepareNavigation()) return
    if (taskId) await TaskService.SetFocusTaskID(taskId)
    focusMode = true
  }
  function exitFocus() {
    focusMode = false
    detailID = activeEditor?.context.inspector?.taskId ?? activeEditor?.context.detailID ?? null
    refresh()
  }

  function sessionSnapshot() {
    return JSON.stringify({ version: 2, sidebar: { visible: sidebarVisible, width: sidebarWidth }, activeId,
      editors: editors.map(editor => editor.id === activeId ? { ...editor, mode: timelineMode, context: currentContext() } : editor), closed: [] })
  }

  async function applySession(state, loadData = true) {
    lastWrittenPayload = ''
    detailID = null
    selectedListID = null
    boardScope = null
    boardStack = []
    query = ''
    newListName = ''
    addingList = false
    view = 'home'
    timelineMode = 'planned'
    if (state) {
      sidebarVisible = state.sidebar.visible
      sidebarWidth = state.sidebar.width
      editors = state.editors
      activeId = state.activeId
      if (activeId) await activateEditor(activeId, true, loadData)
    } else {
      sidebarVisible = true
      sidebarWidth = 240
      const previous = environmentId === 'everything' ? appSettings.last_view : 'home'
      const l = lists.find(x => String(x.id) === appSettings.last_list)
      const kind = previous === 'list' && l ? 'list' : ['home', 'dashboard', 'all', 'today', 'completed', 'search', 'settings', 'board', 'calendar', 'gantt'].includes(previous) ? previous : 'home'
      const editor = newEditor(kind, kind === 'list' ? l.id : '')
      editors = [editor]
      activeId = editor.id
      await activateEditor(editor.id, true, loadData) // activateEditor() also loads the view's data
    }
  }

  async function environmentOperation(action) {
    if (environmentBusy || !sessionReady) throw new Error(tr('env.busy'))
    environmentBusy = true
    try { return await action() }
    catch (e) {
      detailID = activeEditor?.context.inspector?.taskId ?? activeEditor?.context.detailID ?? detailID
      throw e
    } finally { environmentBusy = false }
  }

  async function flushEnvironment() {
    if (!await prepareNavigation(true)) throw new Error(tr('env.saveFirst'))
    await tick()
    await drainSessionWrites()
    if (sessionBlocked) throw new Error(tr('env.saveFirst'))
  }

  async function transitionEnvironment(id, prepared = false) {
    if (id === environmentId) return
    const record = await TaskService.EnvironmentSession(id)
    let state = null
    try { if (record.payload) state = parseEditorSession(record.payload) }
    catch { throw new Error(tr('env.invalidLayout')) }
    if (!prepared) await flushEnvironment()
    const previous = { id: environmentId, revision: sessionRevision, state: parseEditorSession(sessionSnapshot()) }
    await TaskService.ActivateEnvironment(id, record.revision)
    sessionReady = false
    try {
      environmentId = id
      sessionRevision = record.revision
      sessionBlocked = false
      sessionLoadFailed = false
      sessionError = ''
      await applySession(state)
    } catch (e) {
      environmentId = previous.id
      sessionRevision = previous.revision
      try { await TaskService.ActivateEnvironment(previous.id, previous.revision) }
      catch { sessionBlocked = true; sessionError = tr('shell.sessionError') }
      await applySession(previous.state, false)
      throw e
    } finally { sessionReady = true; globalThis.__tcEnv = environmentId }
    environments = await TaskService.Environments()
  }

  async function switchEnvironment(id) {
    return environmentOperation(() => transitionEnvironment(id))
  }

  async function createEnvironment(name) {
    return environmentOperation(async () => {
      await flushEnvironment()
      const created = await TaskService.CreateEnvironment(name)
      environments = await TaskService.Environments()
      await transitionEnvironment(created.id, true)
    })
  }

  async function saveEnvironmentAs(name) {
    return environmentOperation(async () => {
      await awaitServiceIdle()
      await drainSessionWrites()
      captureActive()
      await tick()
      await drainSessionWrites()
      const payload = sessionSnapshot()
      parseEditorSession(payload)
      const created = await TaskService.CreateEnvironmentFromSession(name, payload)
      environments = await TaskService.Environments()
      await transitionEnvironment(created.id, true)
    })
  }

  async function renameEnvironment(env, name) {
    await TaskService.RenameEnvironment(env.id, env.name, name)
    environments = await TaskService.Environments()
  }

  async function deleteEnvironment(env) {
    await TaskService.DeleteEnvironment(env.id, env.revision)
    environments = await TaskService.Environments()
  }

  async function recoverEnvironment(id, snapshot) {
    parseEditorSession(snapshot.payload)
    return environmentOperation(async () => {
      if (id === environmentId) {
        if (!await prepareNavigation(true)) throw new Error(tr('env.saveFirst'))
        await tick()
        await drainSessionWrites()
      }
      const current = await TaskService.EnvironmentSession(id)
      await TaskService.RestoreEnvironmentSession(id, snapshot.revision, current.revision)
      if (id === environmentId) {
        const restored = await TaskService.EnvironmentSession(id)
        sessionReady = false
        sessionRevision = restored.revision
        sessionBlocked = false
        sessionLoadFailed = false
        sessionError = ''
        try { await applySession(parseEditorSession(restored.payload)) }
        finally { sessionReady = true }
      }
      environments = await TaskService.Environments()
    })
  }

  // Continuity: reopen where the user left off (only on first load).
  async function initialiseShell() {
    sessionReady = false
    sessionBlocked = false
    sessionError = ''
    sessionLoadFailed = false
    await Promise.all([refreshLists(), loadSettings()])
    environments = await TaskService.Environments()
    environmentId = await TaskService.ActiveEnvironment()
    globalThis.__tcEnv = environmentId
    let state = null
    try {
      const record = await TaskService.EnvironmentSession(environmentId)
      sessionRevision = record.revision
      if (record.payload) state = parseEditorSession(record.payload)
    } catch {
      sessionLoadFailed = true
      sessionBlocked = true
      sessionError = tr('shell.sessionError')
    }
    await applySession(state)
    sessionReady = true
  }

  function toggleSidebar() {
    if (environmentBusy) return
    sidebarVisible = !sidebarVisible
    if (!sidebarVisible && document.activeElement?.closest('#context-sidebar')) document.getElementById('sidebar-toggle')?.focus()
  }

  async function retrySession() {
    try {
      await drainSessionWrites()
      const record = await TaskService.EnvironmentSession(environmentId)
      if ((sessionLoadFailed || record.revision !== sessionRevision) && !await askConfirm(tr('tabs.replaceSession'))) return
      sessionRevision = record.revision
      lastWrittenPayload = ''
      sessionLoadFailed = false
      sessionBlocked = false
      sessionError = ''
      sessionReady = true
    } catch { sessionError = tr('shell.sessionError') }
  }

  async function resetShell() {
    if (editors.some(editor => hasEditorDraft(editor.context)) && !await askConfirm(tr('tabs.resetDrafts'))) return
    try {
      await drainSessionWrites()
      const record = await TaskService.EnvironmentSession(environmentId)
      sessionRevision = record.revision
      lastWrittenPayload = ''
      sessionBlocked = false
      sessionError = ''
      sidebarVisible = true
      sidebarWidth = 240
      const editor = newEditor('home')
      editors = [editor]
      activeId = editor.id
      sessionLoadFailed = false
      await activateEditor(editor.id, true)
      sessionReady = true
    } catch { sessionError = tr('shell.sessionError') }
  }

  $effect(() => {
    if (activeEditor && activeEditor.mode !== timelineMode) activeEditor.mode = timelineMode
  })

  // Session writes are coalesced, not throttled: at most one write is in
  // flight and one chained behind it, because every chained write reads the
  // newest latestSave. State landing mid-write is therefore never dropped.
  // Identical consecutive payloads are skipped — the effect re-fires for any
  // session-state touch, including ones that don't change the snapshot.
  // Deliberately no setTimeout here: hidden windows throttle timers up to a
  // minute, which would risk losing writes on quit.
  let lastWrittenPayload = ''
  function chainSave() {
    if (saveQueued) return
    saveQueued = true
    saveQueue = saveQueue.then(async () => {
      saveQueued = false
      const request = latestSave
      if (!request || sessionBlocked || request.id !== environmentId) return
      if (request.payload === lastWrittenPayload) return
      try {
        const revision = await TaskService.SaveEnvironmentSession(request.id, request.payload, sessionRevision)
        if (request.id === environmentId) { sessionRevision = revision; lastWrittenPayload = request.payload }
      }
      catch { sessionBlocked = true; sessionError = tr('shell.sessionError') }
    })
  }
  async function drainSessionWrites() {
    // Drain until no new save gets enqueued — a state change landing while a
    // save is in flight only updates latestSave, so the queue can grow
    // while we wait on it.
    let prev
    do { prev = saveQueue; await prev; await tick() } while (saveQueue !== prev || saveQueued)
  }

  $effect(() => {
    if (!sessionReady || sessionBlocked) return
    latestSave = { id: environmentId, payload: sessionSnapshot() }
    chainSave()
  })

  onMount(() => {
    initialiseShell().catch(() => { sessionError = tr('shell.sessionError') })
    // Lets the experience dispatcher flush pending session writes before
    // switching shells, so nothing in flight is lost on unmount.
    globalThis.__tcFlushSession = async () => {
      if (!sessionReady || sessionBlocked) return
      captureActive()
      await tick()
      await drainSessionWrites()
    }
    return () => { delete globalThis.__tcFlushSession; clearTimeout(undoTimer); clearTimeout(errTimer) }
  })
</script>

<svelte:window onkeydown={onKey} />

<div class="app" inert={environmentBusy} aria-busy={environmentBusy}>
  <ActivityBar {activity} onNavigate={navigateActivity} />
  {#if sidebarVisible}
    <div class="sidebar-slot">
      <Sidebar {view} {lists} {selectedListID} {activity} width={sidebarWidth}
        onNavigate={navigate} onSelectList={selectList} onListsChanged={refresh}
        onClose={toggleSidebar} onResize={(width) => sidebarWidth = width}
        onSelectBoard={(l) => openEditor('board', '', { listID: l.id, title: l.name })} />
    </div>
  {/if}
  <div class="workspace-column">
    {#if focusMode}
      <FocusMode onExit={exitFocus} onChanged={refresh} />
    {:else}
    <header class="workspace-header">
      <button id="sidebar-toggle" aria-controls="context-sidebar" aria-expanded={sidebarVisible}
        aria-label={tr(sidebarVisible ? 'shell.hideSidebar' : 'shell.showSidebar')}
        title={tr(sidebarVisible ? 'shell.hideSidebar' : 'shell.showSidebar')} onclick={toggleSidebar}>☰</button>
      <div class="workspace-name">Thought Studio <span aria-hidden="true">/</span>
        <EnvironmentControls {environments} activeId={environmentId} disabled={!sessionReady || environmentBusy || focusMode}
          onSwitch={switchEnvironment} onCreate={createEnvironment} onSaveAs={saveEnvironmentAs} onRename={renameEnvironment} onDelete={deleteEnvironment}
          onRefresh={async () => environments = await TaskService.Environments()} onHistory={TaskService.EnvironmentHistory} onRecover={recoverEnvironment}
          onScope={TaskService.EnvironmentScope}
          onSaveScope={(id, scope) => TaskService.SaveEnvironmentScope(id, scope.mode, scope.listIDs, scope.rootIDs, scope.defaultListID, scope.defaultParentID, scope.revision)}
          onAllLists={() => TaskService.Lists('everything')}
          onTaskName={async (id) => await TaskService.Detail('everything', id)} />
      </div>
      <ExperienceSwitcher active={experience} busy={experienceBusy || environmentBusy || sessionBlocked} onSwitch={onSwitchExperience} />
      <span class="hdr-spacer"></span>
      <SearchBox bind:this={searchBox} onPick={(id) => openDetail(id)} />
      <span class="editor-label">{tr(view === 'list' ? 'nav.lists' : view === 'gantt' && timelineMode === 'activity' ? 'gantt.activity' : 'nav.' + (view === 'dashboard' ? 'lists' : view))}</span>
    </header>
    {#if sessionError}
      <div class="session-error" role="status">{sessionError}
        <button data-retry-session onclick={retrySession}>{tr('tabs.retrySave')}</button>
        <button data-reset-layout onclick={resetShell}>{tr('shell.resetLayout')}</button>
      </div>
    {/if}
    <div class="editor-surface">
    {#if !sessionReady}
      <main id="main-editor" class="empty-workspace" aria-busy="true">{tr('tabs.loading')}</main>
    {:else if activeEditor}
    {#key environmentId + ':' + activeEditor.id}
    <EditorHost editorId={activeId} savedState={activeEditor.context} onState={(patch) => Object.assign(activeEditor.context, patch)} kind={view} revision={refreshKey} {selectedList} {boardScope} capacity={appSettings.capacity || 'normal'} bind:timelineMode
      onOpen={openDetail} onChanged={refresh} onEnterFocus={enterFocus} {offerUndo} onError={notifyError} onBack={boardBack}
      onBoard={(id, name, listID) => {
        const scope = id ? { parentID: id, title: name } : { listID, title: name }
        if (view === 'board') openBoard(scope)
        else openEditor('board', '', scope)
      }}>
    {#if view === 'dashboard'}
      <h1>{tr('nav.lists')}</h1>
      <div class="dash">
        <section>
          <h2>Lists <button class="hbtn" onclick={() => addingList = true}>{tr('dash.newList')}</button></h2>
          {#each lists as l}
            <button class="dash-list" onclick={() => selectList(l)}>
              <span>{l.name}</span>
              <span class="count">{tr('lists.open', { n: l.outstanding })}</span>
            </button>
          {:else}
            <p class="empty">{tr('dash.noLists')}</p>
          {/each}
          {#if addingList}
            <input class="add-input" placeholder={tr('lists.name')} bind:value={newListName} use:focus
              onkeydown={(e) => { if (e.key === 'Enter') quickAddList(); if (e.key === 'Escape') { addingList = false; newListName = '' } }}
              onblur={() => { if (!newListName.trim()) addingList = false }} />
          {:else}
            <button class="dash-newlist" onclick={() => addingList = true}>{tr('dash.newList')}</button>
          {/if}
        </section>
        <section>
          <h2>{tr('dash.today')}</h2>
          {#each todayTasks as t}
            <div class="dash-task"><button onclick={() => openDetail(t.id)}>{t.title}</button></div>
          {:else}<p class="empty">{tr('dash.nothingDue')}</p>{/each}
          <h2>{tr('dash.overdue')}</h2>
          {#each overdueTasks as t}
            <div class="dash-task overdue">
              <button onclick={() => openDetail(t.id)}>{t.title}</button>
              <span class="due">{t.dueDate}</span>
            </div>
          {:else}<p class="empty">{tr('dash.nothingOverdue')}</p>{/each}
        </section>
      </div>

    {:else if view === 'all'}
      <h1>{tr('nav.all')}</h1>
      {#each allByList() as g (g.list.id)}
        <h2 class="group">{g.list.name}</h2>
        <TaskList savedState={activeEditor.context} onState={(patch) => Object.assign(activeEditor.context, patch)} revision={refreshKey} listID={g.list.id} tasks={g.roots}
          onOpenDetail={openDetail} onChanged={refresh} {offerUndo} />
      {:else}
        <p class="empty">{tr('tasks.none')}</p>
      {/each}

    {:else if view === 'today'}
      <h1>{tr('today.title')}</h1>
      <h2 class="group">{tr('today.dueToday')}</h2>
      {#each todayTasks as t (t.id)}
        <div class="due-row"><button class="t" onclick={() => openDetail(t.id)}>{t.title}</button><span class="due">{t.dueDate}</span></div>
      {:else}<p class="empty">{tr('dash.nothingDue')}</p>{/each}
      <h2 class="group">{tr('today.overdue')}</h2>
      {#each overdueTasks as t (t.id)}
        <div class="due-row"><button class="t overdue" onclick={() => openDetail(t.id)}>{t.title}</button><span class="due over">{t.dueDate}</span></div>
      {:else}<p class="empty">{tr('dash.nothingOverdue')}</p>{/each}

    {:else if view === 'completed'}
      <h1>{tr('completed.title')}</h1>
      {#if weekCompleted}<p class="arch-summary">{tr('archive.weekCount', { n: weekCompleted })}</p>{/if}
      <div class="arch-filters">
        <input class="search" placeholder={tr('archive.search')} bind:value={archQuery} />
        <select bind:value={archRange}>
          <option value="all">{tr('archive.range.all')}</option>
          <option value="today">{tr('archive.range.today')}</option>
          <option value="week">{tr('archive.range.week')}</option>
          <option value="month">{tr('archive.range.month')}</option>
          <option value="year">{tr('archive.range.year')}</option>
          <option value="custom">{tr('archive.range.custom')}</option>
        </select>
        {#if archRange === 'custom'}
          <input type="date" bind:value={archFrom} />
          <input type="date" bind:value={archTo} />
        {/if}
      </div>
      {#each filteredArchived as t (t.id)}
        <div class="arch-row">
          <button class="t done" onclick={() => openDetail(t.id)}>{t.title}</button>
          {#if t.archivePinned}<span class="chip" title={tr('archive.pinned')}>●</span>{/if}
          <span class="due">{t.completedAt ? new Date(t.completedAt*1000).toLocaleDateString() : ''}</span>
          <button class="mini" onclick={() => restoreFromArchive(t)}>{tr('archive.restore')}</button>
          <button class="mini" onclick={() => reopenArchived(t)}>{tr('archive.reopen')}</button>
        </div>
      {:else}<p class="empty">{tr('completed.empty')}</p>{/each}

    {:else if view === 'search'}
      <h1>{tr('search.title')}</h1>
      <input class="search" placeholder={tr('search.placeholder')} bind:value={query} oninput={doSearch} use:focus />
      {#if results}
        {#each results as r (r.task.id)}
          <button type="button" class="hit" onclick={() => openDetail(r.task.id)}>
            <span class="hit-title" class:done={r.task.completedAt}>{r.task.title}</span>
            <span class="hit-meta">
              {r.listName}{#each r.breadcrumb as b} / {b.title}{/each}
              {#if r.task.completedAt} · {tr('completed.done')}{/if}
            </span>
          </button>
        {:else}
          <p class="empty">{tr('search.empty')}</p>
        {/each}
      {/if}

    {:else if view === 'settings'}
      <h1>{tr('settings.title')}</h1>
      <div class="settings">
        <h2>{tr('settings.comfort')}</h2>
        <div class="srow"><span>{tr('exp.current')}</span>
          <ExperienceSwitcher active={experience} busy={experienceBusy} onSwitch={onSwitchExperience} />
        </div>
        <label class="srow">{tr('settings.language')}
          <select value={appSettings.language || 'default'}
            onchange={(e) => setPref('language', e.target.value)}>
            <option value="default">{tr('settings.language.default')}</option>
            {#each locales as l}<option value={l.id}>{l.label}</option>{/each}
          </select>
        </label>
        <label class="srow">{tr('settings.textSize')}
          <select value={appSettings.text_size || 'default'}
            onchange={(e) => setPref('text_size', e.target.value)}>
            <option value="default">{tr('settings.textSize.default')}</option>
            <option value="large">{tr('settings.textSize.large')}</option>
            <option value="xlarge">{tr('settings.textSize.xlarge')}</option>
          </select>
        </label>
        <label class="srow">{tr('settings.spacing')}
          <select value={appSettings.density || 'default'}
            onchange={(e) => setPref('density', e.target.value)}>
            <option value="default">{tr('settings.spacing.default')}</option>
            <option value="spacious">{tr('settings.spacing.spacious')}</option>
          </select>
        </label>
        <label class="srow">{tr('settings.archiveRetention')}
          <select value={appSettings.archive_retention_hours ?? '48'}
            onchange={(e) => setPref('archive_retention_hours', e.target.value)}>
            <option value="0">{tr('settings.archive.immediately')}</option>
            <option value="24">{tr('settings.archive.24h')}</option>
            <option value="48">{tr('settings.archive.48h')}</option>
            <option value="168">{tr('settings.archive.7d')}</option>
            <option value="-1">{tr('settings.archive.never')}</option>
          </select>
        </label>
        <div class="srow col">
          <span>{tr('settings.wall')}</span>
          <div class="swatches">
            {#each walls as w}
              <button class="swatch" class:sel={(appSettings.wall || 'none') === w}
                data-wall={w} title={tr('settings.wall.' + w)}
                onclick={() => setPref('wall', w)}></button>
            {/each}
          </div>
        </div>
        <div class="srow col">
          <label class="chk">
            <input type="checkbox" checked={appSettings.wip_on === '1'}
              onchange={(e) => setPref('wip_on', e.target.checked ? '1' : '0')} />
            {tr('settings.wip')}
          </label>
          {#if appSettings.wip_on === '1'}
            <div class="wip-limits">
              {#each ['low', 'normal', 'high'] as cap}
                <label class="wip-cap">
                  <span>{tr('home.capacity.' + cap)}</span>
                  <input type="number" min="1" max="20"
                    value={appSettings['wip_' + cap] || ''}
                    placeholder="—"
                    onchange={(e) => setPref('wip_' + cap, e.target.value)} />
                </label>
              {/each}
            </div>
          {/if}
        </div>

        <h2>{tr('settings.prompts')}</h2>
        <label class="srow">{tr('settings.prompts.enabled')}
          <input type="checkbox" checked={appSettings.prompts_enabled === '1'}
            onchange={(e) => setPref('prompts_enabled', e.target.checked ? '1' : '0')} />
        </label>
        {#if appSettings.prompts_enabled === '1'}
          <label class="srow">{tr('settings.prompts.every')}
            <select value={appSettings.prompt_every_hours || '4'}
              onchange={(e) => setPref('prompt_every_hours', e.target.value)}>
              <option value="2">{tr('settings.prompts.h2')}</option>
              <option value="4">{tr('settings.prompts.h4')}</option>
              <option value="8">{tr('settings.prompts.h8')}</option>
              <option value="24">{tr('settings.prompts.h24')}</option>
            </select>
          </label>
          <p class="hint">{tr('settings.prompts.hint')}</p>
        {/if}

        <h2>{tr('settings.breaks')}</h2>
        <label class="srow">{tr('settings.breaks.enabled')}
          <input type="checkbox" checked={appSettings.break_enabled === '1'}
            onchange={(e) => setPref('break_enabled', e.target.checked ? '1' : '0')} />
        </label>
        {#if appSettings.break_enabled === '1'}
          <label class="srow">{tr('settings.breaks.every')}
            <select value={appSettings.break_interval_min || '45'}
              onchange={(e) => setPref('break_interval_min', e.target.value)}>
              <option value="25">{tr('settings.breaks.m25')}</option>
              <option value="45">{tr('settings.breaks.m45')}</option>
              <option value="60">{tr('settings.breaks.m60')}</option>
              <option value="90">{tr('settings.breaks.m90')}</option>
            </select>
          </label>
          <label class="srow">{tr('settings.breaks.inFocus')}
            <input type="checkbox" checked={appSettings.break_in_focus === '1'}
              onchange={(e) => setPref('break_in_focus', e.target.checked ? '1' : '0')} />
          </label>
          <label class="srow">{tr('settings.breaks.native')}
            <input type="checkbox" checked={appSettings.notify_native === '1'}
              onchange={(e) => setPref('notify_native', e.target.checked ? '1' : '0')} />
          </label>
          <button class="mini-btn" onclick={async () => {
            try { await NotificationService.SendNotification({ id: 'thoughtcompass-test', title: 'Thought Studio', body: tr('settings.breaks.testBody') }) }
            catch { msg = tr('settings.breaks.nativeUnavailable') }
          }}>{tr('settings.breaks.test')}</button>
          <p class="hint">{tr('settings.breaks.hint')}</p>
        {/if}

        <h2>{tr('settings.data')}</h2>
        <p class="path">{tr('settings.dbPath')} <code>{dbPath}</code></p>
        <div class="row">
          <button onclick={backup}>{tr('settings.backup')}</button>
          <button onclick={restore}>{tr('settings.restore')}</button>
        </div>
        {#if msg}<p class="msg">{msg}</p>{/if}
        <p class="hint">{tr('settings.backupHint')}</p>
        <h2>{tr('settings.keys')}</h2>
        <p class="hint">{tr('settings.keysHint')}</p>
        <p class="version">Thought Studio v{appVersion}</p>
      </div>
    {/if}
    </EditorHost>
    {/key}
    {:else}
      <main class="empty-workspace" id="main-editor" tabindex="-1"><p>{tr('tabs.empty')}</p><button onclick={() => navigate('home')}>{tr('nav.home')}</button></main>
    {/if}

  {#if detailID && !focusMode && activeEditor && sessionReady}
    {#key environmentId + ':' + activeId}
    <DetailPanel savedDraft={activeEditor.context.inspector} onDraft={(draft) => activeEditor.context.inspector = draft}
      bind:this={inspector} taskId={detailID} {lists}
      onClose={closeDetail} onNavigate={panelNavigate} onChanged={refresh} {offerUndo}
      onBoard={async (id, name) => { if (await closeDetail()) await openEditor('board', '', { parentID: id, title: name }) }} />
    {/key}
  {/if}

    </div>
    {/if}
  </div>

  {#if errMsg}
    <div class="undo-toast error-toast" role="alert">
      <span>{errMsg}</span>
      <button class="mini-x" onclick={() => errMsg = ''}>×</button>
    </div>
  {/if}

  {#if undo}
    <div class="undo-toast">
      <span>{undo.label}</span>
      <button class="undo-btn" onclick={doUndo}>{tr('undo.undo')}</button>
      <button class="mini-x" onclick={() => undo = null}>×</button>
    </div>
  {/if}

  {#if breakMsg && !focusMode}
    <div class="break-toast">
      <span>{tr('prompt.break')}</span>
      <button onclick={postponeBreak}>{tr('prompt.later')}</button>
      <button onclick={() => breakMsg = false}>{tr('prompt.dismiss')}</button>
    </div>
  {/if}
</div>

<style>
  .app { display: flex; height: 100%; position: relative; }
  .sidebar-slot { flex-shrink: 0; min-height: 0; }
  .workspace-column { display: flex; flex-direction: column; flex: 1; min-width: 0; min-height: 0; }
  .hdr-spacer { flex: 1 1 auto; }
  .workspace-header { display: flex; align-items: center; gap: 10px; min-height: 44px; padding: 4px 12px; border-bottom: 1px solid var(--line); background: var(--panel); }
  .workspace-header button, .session-error button { border: 1px solid var(--line); background: var(--card); border-radius: 5px; color: var(--ink); cursor: pointer; padding: 5px 10px; }
  .workspace-name { display: flex; align-items: center; gap: 6px; font-size: 12px; min-width: 0; }
  .editor-label { margin-left: auto; font-size: 12px; color: var(--mute); }
  .editor-surface { display: flex; flex: 1; min-width: 0; min-height: 0; position: relative; }
  .session-error { padding: 8px 12px; color: var(--danger); background: var(--danger-bg); font-size: 12px; }
  @media (max-width: 900px) {
    .sidebar-slot { position: absolute; left: 54px; top: 0; bottom: 0; z-index: 20; box-shadow: 4px 0 12px rgb(0 0 0 / .15); }
    .editor-surface :global(.panel) { position: absolute; right: 0; top: 0; bottom: 0; z-index: 15; max-width: 100%; }
  }
  h1 { font-size: 17px; margin: 0 0 12px; }
  h2 { font-size: 12px; text-transform: uppercase; letter-spacing: .5px; color: var(--mute); margin: 18px 0 6px; }
  h2.group { margin-top: 14px; }
  .dash { display: grid; grid-template-columns: 1fr 1fr; gap: 8px 32px; max-width: 780px; }
  .dash-list {
    display: flex; justify-content: space-between; width: 100%; padding: 7px 10px;
    border: 1px solid var(--line); border-radius: 6px; background: var(--card);
    cursor: pointer; margin-bottom: 4px; font-size: 13px; text-align: left;
  }
  .dash-list:hover { border-color: var(--dash-line); }
  .dash-task button, .due-row .t, .arch-row .t {
    border: 0; background: none; cursor: pointer; font-size: 13.5px; color: var(--ink);
    padding: 3px 4px; text-align: left;
  }
  .dash-task button:hover, .due-row .t:hover, .arch-row .t:hover, .hit:hover .hit-title { color: var(--accent); }
  .count, .due { font-size: 11.5px; color: var(--mute); }
  .due.over, .dash-task.overdue .due { color: var(--danger); }
  .empty { color: var(--mute); font-size: 12.5px; }
  .due-row, .arch-row { display: flex; align-items: center; gap: 10px; }
  .arch-row .done { text-decoration: line-through; color: var(--mute); }
  .arch-row .mini { border: 1px solid var(--line); background: var(--card); border-radius: 4px; padding: 2px 8px; font-size: 11.5px; cursor: pointer; color: var(--mute); }
  .arch-row .mini:hover { color: var(--accent); border-color: var(--accent); }
  .arch-summary { color: var(--mute); font-size: 13px; margin: 4px 0 12px; }
  .arch-filters { display: flex; gap: 10px; align-items: center; margin-bottom: 14px; flex-wrap: wrap; }
  .arch-filters .search { flex: 1; min-width: 160px; }
  .arch-filters select, .arch-filters input[type="date"] { border: 1px solid var(--line); background: var(--card); border-radius: 6px; padding: 5px 8px; font-size: 12.5px; color: var(--text); }
  .arch-row .chip { color: var(--mute); font-size: 10px; }
  .search {
    width: 100%; max-width: 480px; padding: 7px 12px; border: 1px solid var(--line);
    border-radius: 6px; font-size: 14px; outline: none; margin-bottom: 12px;
  }
  .search:focus { border-color: var(--accent); }
  .hit { display: block; width: 100%; border: 0; background: none; color: var(--ink); text-align: left; font: inherit; padding: 7px 10px; border-radius: 6px; cursor: pointer; }
  .hit:hover, .hit:focus-visible { background: var(--hover); }
  .hit:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
  .hit-title { display: block; font-size: 13.5px; }
  .hit-title.done { text-decoration: line-through; color: var(--mute); }
  .hit-meta { display: block; font-size: 11.5px; color: var(--mute); }
  .settings { max-width: 480px; }
  .settings .path { font-size: 12.5px; color: var(--mute); }
  .settings .row { display: flex; gap: 10px; margin: 14px 0; }
  .settings .row button { padding: 7px 14px; border: 1px solid var(--line); border-radius: 6px; background: var(--card); cursor: pointer; font-size: 13px; }
  .settings .row button:hover { border-color: var(--accent); color: var(--accent); }
  .msg { background: var(--ok-bg); border: 1px solid var(--ok-line); padding: 7px 12px; border-radius: 6px; font-size: 12.5px; }
  .hint { font-size: 12px; color: var(--mute); }
  .srow {
    display: flex; justify-content: space-between; align-items: center;
    font-size: 13px; padding: 6px 0; max-width: 320px;
  }
  .srow select { border: 1px solid var(--line); border-radius: 5px; padding: 3px 6px; font-size: 12.5px; background: var(--card); }
  .version { margin-top: 24px; font-size: 11.5px; color: var(--mute); }
  .srow.col { flex-direction: column; align-items: flex-start; gap: 8px; }
  .wip-limits { display: flex; gap: 14px; }
  .wip-cap { display: flex; flex-direction: column; gap: 4px; font-size: 12px; color: var(--mute); }
  .wip-cap input { width: 60px; border: 1px solid var(--line); border-radius: 5px; padding: 3px 6px; font-size: 12.5px; background: var(--card); color: var(--ink); }
  .swatches { display: flex; gap: 8px; }
  .swatch {
    width: 44px; height: 30px; border-radius: 6px; cursor: pointer;
    border: 2px solid var(--line); padding: 0;
  }
  .swatch:hover { border-color: var(--mute); }
  .swatch.sel { border-color: var(--accent); box-shadow: 0 0 0 2px var(--accent-soft); }
  .swatch[data-wall="none"] { background: var(--panel); }
  .swatch[data-wall="none"]::after { content: '∅'; color: var(--mute); font-size: 12px; }
  .swatch[data-wall="sunset"] { background: linear-gradient(135deg, #f4a261, #e76f51, #6d3b5e); }
  .swatch[data-wall="ocean"]  { background: linear-gradient(160deg, #155e75, #0e7490, #164e63); }
  .swatch[data-wall="forest"] { background: linear-gradient(150deg, #2d4a2b, #4a6741, #1e3320); }
  .swatch[data-wall="dusk"]   { background: linear-gradient(145deg, #2e2a5e, #4a3a7a, #1c1b3a); }
  .swatch[data-wall="dawn"]   { background: linear-gradient(150deg, #e8b4b8, #a77bb0, #5a4a7a); }
  .mini-btn {
    border: 1px solid var(--line); background: none; border-radius: 5px;
    padding: 3px 12px; font-size: 12px; cursor: pointer; color: var(--mute);
  }
  .mini-btn:hover { border-color: var(--accent); color: var(--accent); }
  .error-toast { border-color: color-mix(in srgb, var(--danger) 40%, var(--line)); }
  .undo-toast {
    position: fixed; bottom: 20px; right: 20px; z-index: 30;
    display: flex; align-items: center; gap: 10px;
    background: var(--card); border: 1px solid var(--line); border-radius: 8px;
    padding: 10px 16px; font-size: 13px; box-shadow: 0 4px 18px rgba(0,0,0,.12);
  }
  .undo-btn {
    border: 1px solid var(--accent); background: none; border-radius: 5px;
    padding: 3px 14px; font-size: 12.5px; cursor: pointer; color: var(--accent); font-weight: 600;
  }
  .mini-x { border: 0; background: none; color: var(--mute); cursor: pointer; font-size: 14px; }
  .break-toast {
    position: fixed; bottom: 20px; left: 50%; transform: translateX(-50%);
    display: flex; align-items: center; gap: 10px; z-index: 30;
    background: var(--card); border: 1px solid var(--line); border-radius: 8px;
    padding: 10px 16px; font-size: 13.5px; box-shadow: 0 4px 18px rgba(0,0,0,.12);
  }
  .break-toast button {
    border: 1px solid var(--line); background: none; border-radius: 5px;
    padding: 3px 12px; font-size: 12.5px; cursor: pointer; color: var(--ink);
  }
  .break-toast button:hover { border-color: var(--accent); color: var(--accent); }
  .hbtn {
    float: right; border: 0; background: none; color: var(--accent);
    font-size: 11px; text-transform: none; letter-spacing: 0; cursor: pointer;
  }
  .dash-newlist {
    margin-top: 6px; border: 1px dashed var(--dash-line); background: none; border-radius: 6px;
    color: var(--accent); padding: 7px 10px; width: 100%; cursor: pointer; font-size: 13px;
  }
  .dash-newlist:hover { background: var(--accent-soft); border-color: var(--accent); }
  .add-input {
    margin-top: 6px; width: 100%; padding: 6px 10px; font-size: 13px;
    border: 1px solid var(--accent); border-radius: 6px; outline: none;
  }
</style>
