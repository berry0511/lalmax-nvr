<script lang="ts">
  import { ImageOff } from 'lucide-svelte';
  import { getSnapshotUrl } from '$lib/api';
  import { t } from '$lib/i18n';

  let { cameraId, refresh = false }: { cameraId?: string; refresh?: boolean } = $props();
  let preview = $state<HTMLDivElement>();
  let visible = $state(false);
  let snapshot = $state<{ cameraId: string; url: string }>();

  $effect(() => {
    if (!preview) return;
    if (!window.IntersectionObserver) {
      visible = true;
      return;
    }
    const observer = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting;
    }, { rootMargin: '200px' });
    observer.observe(preview);
    return () => observer.disconnect();
  });

  $effect(() => {
    const id = cameraId;
    const shouldRefresh = refresh;
    if (!id || !visible) return;

    const image = new window.Image();
    let timer: ReturnType<typeof setTimeout>;
    const load = () => {
      const url = new URL(getSnapshotUrl(id), window.location.origin);
      url.searchParams.set('_t', String(Date.now()));
      image.src = url.toString();
    };
    const schedule = () => {
      if (shouldRefresh) timer = setTimeout(load, 12000);
    };

    image.onload = () => {
      snapshot = { cameraId: id, url: image.src };
      schedule();
    };
    image.onerror = schedule;
    load();

    return () => {
      clearTimeout(timer);
      image.onload = null;
      image.onerror = null;
      image.removeAttribute('src');
    };
  });
</script>

<div bind:this={preview} class="relative grid aspect-video w-full place-items-center overflow-hidden th-bg-secondary">
  {#if snapshot && snapshot.cameraId === cameraId}
    <img src={snapshot.url} alt="" class="absolute inset-0 h-full w-full object-cover" />
  {:else}
    <div class="flex flex-col items-center gap-2 text-xs th-text-tertiary">
      <ImageOff size={24} aria-hidden="true" />
      <span>{t('snapshot.unavailable')}</span>
    </div>
  {/if}
</div>
