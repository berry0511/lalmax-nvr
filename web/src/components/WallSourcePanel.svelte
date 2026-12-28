<script lang="ts">
  import { GripVertical, Search, ListPlus, Video, VideoOff, Crosshair } from 'lucide-svelte';
  import { t } from '$lib/i18n';

  type Source = {
    id: string;
    name: string;
    kind: 'camera' | 'stream';
    protocol: string;
    status: string;
    online: boolean;
    snapshot?: string;
  };
  let { sources, slots, selected, autoAdvance = $bindable(), onassign, onfill, ondrag, onend }: {
    sources: Source[];
    slots: (string | null)[];
    selected: number;
    autoAdvance: boolean;
    onassign: (id: string) => void;
    onfill: (ids: string[]) => void;
    ondrag: (event: DragEvent, id: string) => void;
    onend: () => void;
  } = $props();

  let search = $state('');
  let filter = $state<'all' | 'online' | 'unused'>('all');
  let positions = $derived.by(() => {
    const map = new Map<string, number[]>();
    slots.forEach((id, index) => {
      if (id) map.set(id, [...(map.get(id) ?? []), index + 1]);
    });
    return map;
  });
  let query = $derived(search.trim().toLowerCase());
  let matches = $derived(sources.filter(s =>
    !query || [s.name, s.protocol, s.id].some(value => value.toLowerCase().includes(query))));
  let online = $derived(matches.filter(s => s.online));
  let unused = $derived(matches.filter(s => !positions.has(s.id)));
  let filtered = $derived({ all: matches, online, unused });
  let results = $derived(filtered[filter]);
  let fillIds = $derived(online.filter(s => !positions.has(s.id))
    .slice(0, slots.filter(id => !id).length).map(s => s.id));
  const tabs = ['all', 'online', 'unused'] as const;
  const groups = ['camera', 'stream'] as const;
</script>

<aside class="source-panel th-bg-primary th-border th-text-primary" aria-label={t('dashboard.sources')}>
  <div class="panel-top">
    <div class="panel-title flex items-center justify-between">
      <h2 class="font-semibold text-sm">{t('dashboard.sources')}</h2>
      <span class="text-xs th-text-secondary">{t('dashboard.sourceCount', { count: sources.length })}</span>
    </div>
    <div class="target flex items-center gap-2 rounded-md text-xs font-medium" aria-live="polite">
      <Crosshair size={15} />
      {t('dashboard.slot', { index: selected + 1 })} · {slots[selected] ? t('dashboard.replace') : t('dashboard.emptySlot')}
    </div>
    <label class="flex items-center gap-2 rounded-md border th-border px-2 th-text-secondary">
      <Search size={15} />
      <input type="search" class="w-full min-w-0 text-xs bg-transparent py-2" bind:value={search}
        aria-label={t('dashboard.searchSource')} placeholder={t('dashboard.searchSource')} />
    </label>
  </div>
  <div class="flex gap-4 border-b th-border mx-3">
    {#each tabs as tab}
      <button class="filter text-xs th-text-secondary" aria-pressed={filter === tab} onclick={() => filter = tab}>
        {t('dashboard.filter.' + tab)} {filtered[tab].length}
      </button>
    {/each}
  </div>
  <div class="source-list min-h-0 flex-1 overflow-y-auto px-2">
    {#each groups as group}
      {@const rows = results.filter(row => row.kind === group)}
      {#if rows.length}
        <h3 class="text-xs th-text-secondary mt-3 mb-1 px-1">{t('dashboard.group.' + group)} · {rows.length}</h3>
        {#each rows as row (row.id)}
          {@const placed = positions.get(row.id)}
          <button class="source-row flex items-center gap-2 w-full text-left rounded-lg px-1 py-2"
            title={row.name + ' · ' + row.id} draggable="true"
            ondragstart={(event) => ondrag(event, row.id)} ondragend={onend}
            onclick={() => onassign(row.id)}>
            <GripVertical class="th-text-muted shrink-0" size={13} />
            <span class="thumbnail th-bg-tertiary th-text-secondary">
              {#if row.snapshot}<img src={row.snapshot} alt="" draggable="false" />
              {:else if row.online}<Video size={16} />{:else}<VideoOff size={16} />{/if}
            </span>
            <span class="min-w-0 flex-1">
              <span class="block text-xs font-medium truncate">{row.name}</span>
              <span class="block truncate th-text-secondary text-[11px] mt-1">
                <span class="dot" class:online={row.online}></span>
                {row.status} · {row.protocol}
              </span>
            </span>
            <span class="placement th-bg-tertiary th-text-secondary truncate" class:unused={!placed}>
              {placed ? t('dashboard.slot', { index: placed.join(', ') }) : t('dashboard.filter.unused')}
            </span>
          </button>
        {/each}
      {/if}
    {/each}
    {#if !results.length}
      <p class="text-xs th-text-secondary py-6 text-center">{t('dashboard.noSearchResults')}</p>
    {/if}
  </div>
  <footer class="border-t th-border">
    <label class="flex items-center gap-2 text-xs">
      <input type="checkbox" bind:checked={autoAdvance} />{t('dashboard.advance')}
    </label>
    <button class="btn btn-sm btn-outline" disabled={!fillIds.length} onclick={() => onfill(fillIds)}
      title={t('dashboard.fillHint')}>
      <ListPlus size={15} />{t('dashboard.fillEmpty', { count: fillIds.length })}
    </button>
  </footer>
</aside>

<style>
  .source-panel {
    grid-area: 1 / 2 / -1 / 3;
    display: flex;
    flex-direction: column;
    min-height: 0;
    min-width: 0;
    border-width: 1px;
    border-radius: 12px;
    overflow: hidden;
  }
  .panel-top, footer { display: grid; gap: 10px; padding: 12px; }
  .panel-top { padding-bottom: 0; }
  .target, .placement.unused {
    background: color-mix(in srgb, var(--color-primary) 10%, transparent);
    color: var(--color-primary);
  }
  .target { padding: 8px 10px; }
  .filter { padding: 10px 0; border-bottom: 2px solid transparent; cursor: pointer; }
  .filter[aria-pressed=true] { color: var(--color-primary); border-color: currentColor; font-weight: 600; }
  .source-row { cursor: grab; }
  .source-row:hover, .source-row:focus-visible { background: var(--bg-secondary); }
  .thumbnail { display: grid; place-items: center; width: 42px; height: 32px; border-radius: 5px; overflow: hidden; }
  .thumbnail img { width: 100%; height: 100%; object-fit: cover; }
  .dot { display: inline-block; width: 6px; height: 6px; border-radius: 50%; background: var(--color-warning); }
  .dot.online { background: var(--color-success); }
  .placement { max-width: 30%; padding: 2px 5px; font-size: 11px; border-radius: 5px; }
  footer input { accent-color: var(--color-primary); }
  @media (max-width: 760px), (max-height: 560px) {
    .panel-title { display: none; }
    .panel-top, footer { display: flex; align-items: center; gap: 6px; padding: 6px; }
    .panel-top { padding-bottom: 0; }
    .panel-top label { flex: 1; min-width: 0; }
    .target { padding: 7px; }
    footer { justify-content: space-between; flex-wrap: wrap; }
    .filter { padding: 6px 0; }
    .source-list h3 { margin-top: 5px; }
  }
  @media (max-width: 760px) {
    .source-panel { grid-area: 2 / 1; }
  }
</style>
