<script>
  import { TaskService } from './api.js'
  import { t as tr } from '../i18n/index.svelte.js'

  let { onPick } = $props()

  let query = $state('')
  let results = $state(null)
  let open = $state(false)
  let activeIdx = $state(-1)
  let inputEl
  let debounce

  async function search() {
    if (!query.trim()) { results = null; open = false; return }
    results = await TaskService.Search(query)
    open = true
    activeIdx = -1
  }
  function oninput() {
    clearTimeout(debounce)
    debounce = setTimeout(search, 150)
  }
  function pick(r) {
    open = false
    query = ''
    results = null
    inputEl?.blur()
    onPick?.(r.task.id)
  }
  function onkeydown(e) {
    if (e.key === 'Escape') {
      if (open) { open = false; e.stopPropagation() }
      else if (query) { query = ''; results = null }
      inputEl?.blur()
      return
    }
    if (!open || !results?.length) return
    if (e.key === 'ArrowDown') { e.preventDefault(); activeIdx = (activeIdx + 1) % results.length }
    else if (e.key === 'ArrowUp') { e.preventDefault(); activeIdx = activeIdx <= 0 ? results.length - 1 : activeIdx - 1 }
    else if (e.key === 'Enter' && activeIdx >= 0) { e.preventDefault(); pick(results[activeIdx]) }
    else if (e.key === 'Enter' && results.length) { e.preventDefault(); pick(results[0]) }
  }
  function onblur() {
    // Delay so a click on a result lands before the dropdown closes.
    setTimeout(() => open = false, 150)
  }
  export function focus() { inputEl?.focus() }
</script>

<div class="searchbox">
  <input bind:this={inputEl} id="global-search" class="searchbox-input" type="search" role="combobox" aria-expanded={open} aria-controls="searchbox-drop"
    aria-label={tr('search.title')} placeholder={tr('search.placeholder')}
    bind:value={query} {oninput} {onkeydown} {onblur} onfocus={() => { if (results) open = true }} />
  {#if open && results}
    <div class="searchbox-drop" id="searchbox-drop" role="listbox">
      {#each results as r, i (r.task.id)}
        <button type="button" role="option" aria-selected={i === activeIdx} class="searchbox-hit" class:active={i === activeIdx} onmousedown={(e) => { e.preventDefault(); pick(r) }}>
          <span class="hit-title" class:done={r.task.completedAt}>{r.task.title}</span>
          <span class="hit-meta">{r.listName}{#each r.breadcrumb as b} / {b.title}{/each}</span>
        </button>
      {:else}
        <p class="searchbox-empty">{tr('search.empty')}</p>
      {/each}
    </div>
  {/if}
</div>

<style>
  .searchbox { position: relative; min-width: 180px; max-width: 320px; flex: 1 1 220px; }
  .searchbox-input { width: 100%; box-sizing: border-box; border: 1px solid var(--line); background: var(--card); border-radius: 6px; color: var(--ink); padding: 5px 10px; font: inherit; }
  .searchbox-drop { position: absolute; top: calc(100% + 4px); left: 0; right: 0; z-index: 60; background: var(--panel); border: 1px solid var(--line); border-radius: 8px; box-shadow: 0 8px 24px rgba(0,0,0,.25); max-height: 320px; overflow-y: auto; padding: 4px; }
  .searchbox-hit { display: flex; flex-direction: column; align-items: flex-start; width: 100%; text-align: left; border: none; background: none; color: var(--ink); padding: 7px 9px; border-radius: 5px; cursor: pointer; font: inherit; }
  .searchbox-hit:hover, .searchbox-hit.active { background: var(--hover); }
  .hit-title.done { text-decoration: line-through; opacity: .6; }
  .hit-meta { font-size: 11px; color: var(--muted); }
  .searchbox-empty { margin: 6px 9px; font-size: 12px; color: var(--muted); }
</style>
