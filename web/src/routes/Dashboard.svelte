<script lang="ts">
  import { onDestroy, onMount, setContext } from 'svelte';
  import {
    getDashboardCameras,
    getCredentials,
    listProtocols,
    DEFAULT_PROTOCOLS,
    buildProtocolsMap,
    normalizeProtocol,
    getProtocolCapabilities,
    apiRequest,
    subscribeNvrEvents,
    streamMediaURL,
    listStreams,
    playGB28181Stream,
  } from '$lib/api';  import type { NvrEvent } from '$lib/api';
  import type { Camera, ProtocolInfo, StreamInfo } from '$lib/api';
  import { isGB28181PlayProvisioning } from '$lib/api/gb28181';
  import { getStreamStatus } from '$lib/api/streams';
  import { t } from '$lib/i18n';
  import { loadGBChannelNames, gbDisplayName, cameraDisplayName, type ChannelNames } from '$lib/gb-channel-names';
  import { showToast } from '$lib/toast';
  import { Loader2, AlertCircle, Video, VideoOff, X, Check, Undo2, ImageOff, CircleCheck, CirclePause, WifiOff, LayoutGrid, Plus, Play } from 'lucide-svelte';
  import WallSourcePanel from '../components/WallSourcePanel.svelte';
  import PtzControl from '../components/PtzControl.svelte';
  import VideoPlayer from '../components/VideoPlayer.svelte';
  import WebRTCPlayer from '../components/WebRTCPlayer.svelte';
  import FlvPlayer from '../components/FlvPlayer.svelte';
  // WasmPlayer is lazy-loaded to keep main bundle small (~180 KB WebCodecs/AI deps)
  import { getStreamingSettings } from '$lib/api/settings';
  import { formatDate } from '$lib/format';
  import { createSnapshotManager } from '$lib/snapshot';
  import { createReconnectCoordinator } from '$lib/reconnect-coordinator.svelte';

  let gbNames = $state<ChannelNames>(new Map());
  function cameraTitle(camera: Camera): string { return cameraDisplayName(gbNames, camera); }
  function streamTitle(stream: StreamInfo): string { return gbDisplayName(gbNames, [stream.stream_id, stream.camera_id], stream.name || stream.camera_name || stream.stream_id); }

  type GridLayout = 1 | 4 | 6 | 9 | 16;
  const LAYOUT_OPTIONS: GridLayout[] = [1, 4, 6, 9, 16];
  const GRID_COLS_CLASS: Record<GridLayout, string> = {
    1: 'grid-cols-1',
    4: 'grid-cols-2',
    6: 'grid-cols-3',
    9: 'grid-cols-3',
    16: 'grid-cols-4',
  };
  let loading = $state(true);
  let error = $state('');
  let expandedCameraId = $state<string | null>(null);

  // Page Visibility — pause/resume all players when tab hidden/visible
  let tabVisible = $state(true);

  let ptzOpenIndex = $state(-1);

  let allCameras = $state<Camera[]>([]);
  let allStreams = $state<StreamInfo[]>([]);
  let refreshingStreams = false;
  // Status polling must not tear down a healthy player on one transient
  // inactive response. Two consecutive polls (20s) are required to mark an
  // already-online stream offline.
  const offlinePollCounts = new Map<string, number>();
  let streamStatusTimer: number | undefined;
  let dashboardDisposed = false;
  onDestroy(() => {
    dashboardDisposed = true;

    if (streamStatusTimer !== undefined) {
      window.clearInterval(streamStatusTimer);
    }

  });

  interface WallSource {
    id: string;
    name: string;
    kind: 'camera' | 'stream';
    camera?: Camera;
    stream?: StreamInfo;
  }

  function buildWallSources(cameras: Camera[], streams: StreamInfo[]): WallSource[] {
    const covered = new Set<string>();
    const cameraIds = new Set(cameras.map((cam) => cam.id));
    for (const cam of cameras) {
      covered.add(cam.id);
      if (cam.stream_id) covered.add(cam.stream_id);
    }
    const items: WallSource[] = cameras.map((cam) => ({
      id: cam.id,
      name: cameraTitle(cam),
      kind: 'camera',
      camera: cam,
    }));
    const seen = new Set<string>();
    for (const stream of streams) {
      if (!stream.stream_id || covered.has(stream.stream_id) || seen.has(stream.stream_id)) continue;
      if (stream.camera_id && cameraIds.has(stream.camera_id)) continue;
      seen.add(stream.stream_id);
      items.push({
        id: stream.stream_id,
        name: streamTitle(stream),
        kind: 'stream',
        stream,
      });
    }
    return items;
  }

  let wallSources = $derived(buildWallSources(allCameras, allStreams));
  let streamById = $derived(new Map(
    wallSources.filter((source) => source.kind === 'stream' && source.stream).map((source) => [source.id, source.stream!]),
  ));
  let configOpen = $state(false);
  let applyingLayout = $state(false);
  let gridLayout = $state<GridLayout>(4);
  let fit = $state<'contain' | 'cover'>('contain');
  let visibleSlots = $derived(slotAssignments.slice(0, gridLayout));
  let pendingVisibleSlots = $derived(pendingSlotAssignments.slice(0, pendingGridLayout));
  let slotAssignments = $state<(string | null)[]>([null, null, null, null]);
  let pendingGridLayout = $state<GridLayout>(4);
  let pendingSlotAssignments = $state<(string | null)[]>([null, null, null, null]);
  let editingSlotIndex = $state(0);

  let cameraById = $derived(new Map(allCameras.map(c => [c.id, c])));
  let assignedCameraIds = $derived(
    [...new Set(visibleSlots.filter((id): id is string => !!id))]
  );
  let hasAnyAssignment = $derived(visibleSlots.some(id => !!id));

  type GBPlayState = 'starting' | 'ready' | 'error';

  let gbPlayStates = $state<Record<string, GBPlayState>>({});
  let gbPlayErrors = $state<Record<string, string>>({});

  // The GB28181 signaling request is independent of WebRTC playback.
  // WebRTCPlayer itself handles WHEP startup and reconnection; do not block
  // its creation on sampled FPS/Publisher statistics from EnsurePlay.
  const gbPlayInFlight = new Set<string>();
  // Re-ensure only if the dashboard never received decoded WHEP video.
  // The backend owns its 45-second new-INVITE grace and recovery cooldown.
  const gbVideoReady = new Set<string>();
  const gbLastEnsureAt = new Map<string, number>();
  const GB_ENSURE_RETRY_MS = 20000;

  function isGB28181WallCamera(camera: Camera): boolean {
    return normalizeProtocol(camera.protocol || '') === 'gb28181';
  }

  function getGB28181Ids(camera: Camera): {
    deviceId: string;
    channelId: string;
  } | null {
    if (!isGB28181WallCamera(camera)) return null;

    const parts = camera.id.split(':');
    if (parts.length !== 2 || !parts[0] || !parts[1]) return null;

    return {
      deviceId: parts[0],
      channelId: parts[1],
    };
  }

  async function ensureDashboardGBPlay(camera: Camera): Promise<void> {
    const ids = getGB28181Ids(camera);
    if (!ids || dashboardDisposed) return;

    const cameraId = camera.id;
    if (gbPlayInFlight.has(cameraId)) return;
    if (!visibleSlots.includes(cameraId)) return;

    gbPlayInFlight.add(cameraId);
    gbLastEnsureAt.set(cameraId, Date.now());
    gbPlayStates[cameraId] = 'starting';
    delete gbPlayErrors[cameraId];

    try {
      // EnsurePlay creates/reuses a SIP/RTP session. Its "starting" result
      // does not mean WHEP must wait: WebRTCPlayer probes the real endpoint
      // and retries on initial 404/connection failures by itself.
      await playGB28181Stream({
        device_id: ids.deviceId,
        channel_id: ids.channelId,
        stream_id: streamIdFor(cameraId),
        ensure: true,
      });

      if (!dashboardDisposed && visibleSlots.includes(cameraId)) {
        gbPlayStates[cameraId] = 'ready';
      }
    } catch (err) {
      if (!dashboardDisposed && visibleSlots.includes(cameraId)) {
        // A simultaneous Play is still committing camera configuration.
        // A later media event or the normal retry can resolve this state.
        if (isGB28181PlayProvisioning(err)) {
          gbPlayStates[cameraId] = gbVideoReady.has(cameraId) ? 'ready' : 'starting';
          return;
        }
        // Do not unmount an already-working WHEP player because of a SIP or
        // media-stat API error. Display a non-blocking retry indication.
        gbPlayStates[cameraId] = 'error';
        gbPlayErrors[cameraId] = err instanceof Error ? err.message : String(err);
      }
    } finally {
      gbPlayInFlight.delete(cameraId);
    }
  }

  function onDashboardPlayerStateChange(event: CustomEvent<{ cameraId: string; state: string }>) {
    const { cameraId, state } = event.detail || {};
    const camera = cameraById.get(cameraId);
    if (!camera || !isGB28181WallCamera(camera) || defaultProtocol !== 'webrtc') return;
    if (state === 'playing') {
      gbVideoReady.add(cameraId);
      if (gbPlayStates[cameraId] === 'starting') gbPlayStates[cameraId] = 'ready';
    } else gbVideoReady.delete(cameraId);
  }

  function retryUnreadyGBPlayers() {
    if (dashboardDisposed || loading || defaultProtocol !== 'webrtc') return;
    const now = Date.now();
    for (const id of assignedCameraIds) {
      const cam = cameraById.get(id);
      if (!cam || !isGB28181WallCamera(cam) || gbVideoReady.has(id) || gbPlayInFlight.has(id)) continue;
      if (now - (gbLastEnsureAt.get(id) ?? now) < GB_ENSURE_RETRY_MS) continue;
      void ensureDashboardGBPlay(cam);
    }
  }

  function retryDashboardGBPlay(camera: Camera): void {
    if (gbPlayInFlight.has(camera.id)) return;
    delete gbPlayErrors[camera.id];
    gbPlayStates[camera.id] = 'starting';
    void ensureDashboardGBPlay(camera);
  }

  // One EnsurePlay per assigned camera on Dashboard mount/assignment.
  // Status polling must NOT repeatedly restart the underlying SIP/RTP stream.
  $effect(() => {
    const ids = assignedCameraIds;
    const cameras = cameraById;
    for (const cameraId of ids) {
      const camera = cameras.get(cameraId);
      if (!camera || !isGB28181WallCamera(camera)) continue;
      if (!gbPlayStates[cameraId] && !gbPlayInFlight.has(cameraId)) {
        void ensureDashboardGBPlay(camera);
      }
    }
  });

  // Snapshot state
  let snapshotUrls = $state<Record<string, string>>({});
  let snapshotLoading = $state<Record<string, boolean>>({});
  let snapshotTransientErrors = $state<Record<string, boolean>>({});
  let alarmFlash = $state<Record<string, number>>({});
  let tourOn = $state(false);
  let tourIndex = $state(0);
  let instantReplayId = $state<string | null>(null);

  let streamPlayURLs = $state<Record<string, Record<string, string>>>({});

  // Snapshot manager — handles fetch, interval, and cleanup lifecycle
  const snapshotMgr = createSnapshotManager({
    intervalMs: 3000,
    getCredentials,
    onUrlUpdate: (id, url) => { snapshotUrls[id] = url; },
    onUrlRevoke: (id) => {
      if (snapshotUrls[id]) { URL.revokeObjectURL(snapshotUrls[id]); delete snapshotUrls[id]; }
    },
    onLoadingChange: (id, val) => { snapshotLoading[id] = val; },
    onErrorChange: (id, val) => {
      if (val) { snapshotTransientErrors[id] = true; } else { delete snapshotTransientErrors[id]; }
    },
    onUnsupported: (id) => { /* tracked internally by manager */ },
  });

  // Protocol capabilities for capability-based checks
  let protocolsMap = $state<Map<string, ProtocolInfo>>(buildProtocolsMap(DEFAULT_PROTOCOLS));
  const STORAGE_KEY = 'dashboard-layout-v2';
  const LEGACY_STORAGE_KEY = 'dashboard-selected-cameras';

  // Default streaming protocol from settings
  let defaultProtocol = $state<string>('flv');

  // Lazy-loaded WasmPlayer component (only loads when 'wasm' protocol is selected)
  let WasmPlayerComponent = $state<any>(null);
  let wasmPlayerLoading = $state(false);
  let wasmPlayerError = $state('');

  // Lazy-loaded FMP4Player component (only loads when 'fmp4' protocol is selected)
  let FMP4PlayerComponent = $state<any>(null);
  let fmp4PlayerLoading = $state(false);

  async function loadWasmPlayer() {
    if (WasmPlayerComponent || wasmPlayerLoading) return;
    wasmPlayerLoading = true;
    wasmPlayerError = '';
    try {
      const mod = await import('../components/WasmPlayer.svelte');
      WasmPlayerComponent = mod.default;
    } catch (e) {
      console.error('Failed to load WasmPlayer:', e);
      wasmPlayerError = String(e);
      showToast(t('dashboard.wasmPlayerFailed'), 'error');
    } finally {
      wasmPlayerLoading = false;
    }
  }

  async function loadFMP4Player() {
    if (FMP4PlayerComponent || fmp4PlayerLoading) return;
    fmp4PlayerLoading = true;
    try {
      const mod = await import('../components/FMP4Player.svelte');
      FMP4PlayerComponent = mod.default;
    } catch (e) {
      console.error('Failed to load FMP4Player:', e);
    } finally {
      fmp4PlayerLoading = false;
    }
  }

  // Reconnection coordinator — limits concurrent reconnects, global exponential backoff,
  // and backend pressure detection (HTTP 503 triggers 10s global cooldown)
  const reconnectCoordinator = createReconnectCoordinator();
  setContext('reconnect-coordinator', reconnectCoordinator);

  function normalizeLayout(value: unknown): GridLayout {
    if (value === 1 || value === 4 || value === 6 || value === 9 || value === 16) return value;
    return 4;
  }

  function normalizeSlots(layout: GridLayout, slots: unknown): (string | null)[] {
    const values: unknown[] = Array.isArray(slots) ? slots : [];
    const count = Math.min(16, Math.max(layout, values.length));
    return Array.from({ length: count }, (_, i) => {
      const id = values[i];
      return typeof id === 'string' && id ? id : null;
    });
  }

  function loadLegacyCameraIds(): string[] {
    try {
      const raw = localStorage.getItem(LEGACY_STORAGE_KEY);
      if (raw) {
        const ids: string[] = JSON.parse(raw);
        if (Array.isArray(ids)) return ids.filter(id => typeof id === 'string');
      }
    } catch (e) { console.warn('Failed to load legacy camera IDs:', e); }
    return [];
  }

  function loadSavedLayout(): SavedLayout {
    try {
      const raw = localStorage.getItem(STORAGE_KEY);
      if (raw) {
        const data = JSON.parse(raw);
        const layout = normalizeLayout(data?.layout);
        return { layout, slots: normalizeSlots(layout, data?.slots), fit: data?.fit === 'cover' ? 'cover' : 'contain' };
      }
    } catch (e) { console.warn('Failed to load saved layout:', e); }

    const legacy = loadLegacyCameraIds();
    if (legacy.length > 0) {
      const layout: GridLayout = 4;
      const slots = normalizeSlots(layout, legacy);
      return { layout, slots, fit: 'contain' };
    }

    return { layout: 4, slots: normalizeSlots(4, []), fit: 'contain' };
  }

  type SavedLayout = { layout: GridLayout; slots: (string | null)[]; fit: 'contain' | 'cover' };

  async function loadAccountLayout(): Promise<SavedLayout> {
    const local = loadSavedLayout();
    try {
      const remote = await apiRequest<{layout: number; slots: unknown[]; fit?: unknown} | null>('/users/me/preferences/dashboard');
      if (remote !== null) {
        const layout = normalizeLayout(remote.layout);
        return { layout, slots: normalizeSlots(layout, remote.slots), fit: remote.fit === 'cover' ? 'cover' : 'contain' };
      }
      // One-time import for existing installations. Do not upload defaults as preferences.
      if (localStorage.getItem(STORAGE_KEY) || loadLegacyCameraIds().length > 0) {
        await apiRequest('/users/me/preferences/dashboard', {
          method: 'PUT',
          body: JSON.stringify(local),
        });
      }
    } catch (e) {
      console.warn('Account dashboard layout unavailable; using local fallback:', e);
      showToast('大屏云端配置不可用，暂时使用本机配置', 'warning');
    }
    return local;
  }

  async function persistAccountLayout(value: SavedLayout): Promise<void> {
    try {
      await apiRequest('/users/me/preferences/dashboard', {
        method: 'PUT',
        body: JSON.stringify(value),
      });
    } catch (e) {
      console.error('Failed to save dashboard layout to account:', e);
      showToast('大屏配置未同步到服务器，请检查连接后重新保存', 'error');
    }
  }

  // Preserve save order when layouts are switched faster than the network responds.
  let preferenceWrite = Promise.resolve();
  function saveLayout() {
    const value: SavedLayout = { layout: gridLayout, slots: [...slotAssignments], fit };
    localStorage.setItem(STORAGE_KEY, JSON.stringify(value));
    preferenceWrite = preferenceWrite.then(() => persistAccountLayout(value));
  }

  function getAssignedIds(slots: (string | null)[]): string[] {
    return [...new Set(slots.filter((id): id is string => !!id))];
  }

  function setGridLayout(layout: GridLayout, persist = true) {
    gridLayout = layout;
    slotAssignments = normalizeSlots(layout, slotAssignments);
    shrinkToGrid();
    if (persist) {
      saveLayout();
      void loadCameraPlayURLs(getAssignedIds(slotAssignments.slice(0, layout)));
    }
  }

  let pendingFit = $state<SavedLayout['fit']>('contain');
  let currentLayout = $derived(configOpen ? pendingGridLayout : gridLayout);
  let currentFit = $derived(configOpen ? pendingFit : fit);
  let autoAdvance = $state(true);
  let editHistory = $state<(SavedLayout & { selected: number })[]>([]);
  let drag = $state<{ source: string } | { from: number } | null>(null);
  let dropIndex = $state(-1);

  function openConfig(slotIndex?: number) {
    if (tourOn) toggleTour();
    shrinkToGrid();
    closePtz();
    instantReplayId = null;
    pendingGridLayout = gridLayout;
    pendingSlotAssignments = [...slotAssignments];
    pendingFit = fit;
    editingSlotIndex = slotIndex ?? Math.max(0, visibleSlots.indexOf(null));
    editHistory = [];
    configOpen = true;
  }

  function cancelConfig() {
    if (applyingLayout) return;
    endDrag();
    editHistory = [];
    configOpen = false;
  }

  function checkpoint() {
    if (editHistory.length >= 50) editHistory.shift();
    editHistory.push({ layout: pendingGridLayout, slots: [...pendingSlotAssignments], fit: pendingFit, selected: editingSlotIndex });
  }

  function undo() {
    const last = editHistory.pop();
    if (!last) return;
    pendingGridLayout = last.layout;
    pendingSlotAssignments = last.slots;
    pendingFit = last.fit;
    editingSlotIndex = last.selected;
  }

  function editorKey(event: KeyboardEvent) {
    if (!configOpen || applyingLayout || event.isComposing || event.defaultPrevented) return;
    if (event.key === 'Escape') {
      if (drag) endDrag();
      else cancelConfig();
    } else if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'z' && !event.shiftKey) {
      if (event.target instanceof HTMLInputElement && event.target.type === 'search') return;
      event.preventDefault();
      undo();
    }
  }

  function changeLayout(layout: GridLayout) {
    if (!configOpen) return setGridLayout(layout);
    if (layout === pendingGridLayout) return;
    checkpoint();
    pendingGridLayout = layout;
    pendingSlotAssignments = normalizeSlots(layout, pendingSlotAssignments);
    if (editingSlotIndex >= layout) editingSlotIndex = Math.max(0, pendingVisibleSlots.indexOf(null));
  }

  function toggleFit() {
    const next = currentFit === 'contain' ? 'cover' : 'contain';
    if (configOpen) {
      checkpoint();
      pendingFit = next;
    } else {
      fit = next;
      saveLayout();
    }
  }

  function assign(index: number, id: string | null) {
    if (pendingSlotAssignments[index] !== id) {
      checkpoint();
      pendingSlotAssignments[index] = id;
    }
    editingSlotIndex = index;
    if (!id || !autoAdvance) return;
    const next = pendingVisibleSlots.indexOf(null, index + 1);
    const first = next >= 0 ? next : pendingVisibleSlots.indexOf(null);
    if (first >= 0) editingSlotIndex = first;
  }

  function fillEmpty(ids: string[]) {
    if (!ids.length || !pendingVisibleSlots.includes(null)) return;
    checkpoint();
    let i = 0;
    for (let index = 0; index < pendingGridLayout && i < ids.length; index++) {
      if (!pendingSlotAssignments[index]) pendingSlotAssignments[index] = ids[i++];
    }
    const next = pendingVisibleSlots.indexOf(null);
    if (next >= 0) editingSlotIndex = next;
  }

  function startDrag(event: DragEvent, item: NonNullable<typeof drag>) {
    drag = item;
    if (event.dataTransfer) {
      event.dataTransfer.effectAllowed = 'from' in item ? 'move' : 'copy';
      event.dataTransfer.setData('text/plain', 'monitor-wall');
    }
  }

  function endDrag() {
    drag = null;
    dropIndex = -1;
  }

  function drop(event: DragEvent, index: number) {
    event.preventDefault();
    const item = drag;
    endDrag();
    if (!item || applyingLayout) return;
    if ('source' in item) return assign(index, item.source);
    const from = item.from;
    const slots = pendingSlotAssignments;
    if (slots[from] === slots[index]) return;
    checkpoint();
    [slots[from], slots[index]] = [slots[index], slots[from]];
    editingSlotIndex = index;
  }

  // Keep committed players mounted during edits, even when temporarily removed.
  // Match by occurrence so the same source can appear in more than one cell.
  function playerKey(slots: (string | null)[], index: number) {
    const id = slots[index];
    return id ? slots.slice(0, index).filter(value => value === id).length + ':' + id : 'empty:' + index;
  }

  let previewKeys = $derived(configOpen ? pendingVisibleSlots.map((_, i) => playerKey(pendingVisibleSlots, i)) : []);
  let playingKeys = $derived(visibleSlots.map((_, i) => playerKey(visibleSlots, i)));

  function cellPosition(index: number): string {
    if (index < 0) return 'display:none';
    if (pendingGridLayout === 6) {
      // The first tile occupies the upper left 2×2 square.
      if (index === 0) return 'grid-area:1 / 1 / span 2 / span 2';
      if (index <= 2) return 'grid-area:' + index + ' / 3';
      return 'grid-area:3 / ' + (index - 2);
    }
    const columns = Math.sqrt(pendingGridLayout);
    return 'grid-area:' + (Math.floor(index / columns) + 1) + ' / ' + (index % columns + 1);
  }

  async function applyLayoutConfig() {
    if (applyingLayout) return;
    applyingLayout = true;
    try {
      await loadCameraPlayURLs(getAssignedIds(pendingVisibleSlots));
      gridLayout = pendingGridLayout;
      slotAssignments = [...pendingSlotAssignments];
      fit = pendingFit;
      saveLayout();
      editHistory = [];
      configOpen = false;
    } finally {
      applyingLayout = false;
    }
  }

  function wallSourceLabel(source: WallSource): string {
    if (source.kind === 'camera') return source.camera?.protocol || '';
    switch (source.stream?.source_type) {
      case 'camera':
        return t('streams.sourceCamera');
      case 'voip':
        return t('streams.sourceVoIP');
      case 'iptv':
        return t('streams.sourceIPTV');
      case 'emby':
        return t('streams.sourceEmby');
      case 'rtmp_push':
        return t('streams.sourceRTMPPush');
      case 'srt_push':
        return t('streams.sourceSRTPush');
      case 'whip_push':
        return t('streams.sourceWHIPPush');
      case 'relay_pull':
        return t('streams.sourceRelayPull');
      case 'push':
        return t('streams.sourcePush');
      default:
        return source.stream?.source_type?.toUpperCase() || t('streams.sourceStream');
    }
  }

  let editorSources = $derived(configOpen ? wallSources.map(source => {
    const stream = source.stream ?? (source.camera ? streamForCamera(source.camera) : undefined);
    return {
      id: source.id, name: source.name, kind: source.kind,
      protocol: wallSourceLabel(source),
      online: !!stream && getStreamStatus(stream) === 'online',
      status: getStreamStatusBadge(stream).text,
      snapshot: snapshotUrls[source.id],
    };
  }) : []);

  let editorById = $derived(new Map(editorSources.map(source => [source.id, source])));

  async function loadWallStreams(): Promise<StreamInfo[]> {
    const pageSize = 100;
    const first = await listStreams({ limit: pageSize, offset: 0 });
    const total = Math.min(first.total, 500);
    const offsets = Array.from(
      { length: Math.ceil((total - pageSize) / pageSize) },
      (_, index) => (index + 1) * pageSize,
    );
    const remaining = await Promise.all(offsets.map((offset) => listStreams({ limit: pageSize, offset })));
    return [...first.streams, ...remaining.flatMap((page) => page.streams)];
  }

  async function refreshWallStreams() {
    if (refreshingStreams) return;
    refreshingStreams = true;
    try {
      const refreshed = await loadWallStreams();
      const currentById = new Map(allStreams.map((stream) => [stream.stream_id, stream]));
      const refreshedIDs = new Set(refreshed.map((stream) => stream.stream_id));
      const listChanged = refreshedIDs.size !== currentById.size ||
        [...refreshedIDs].some((id) => !currentById.has(id));
      const nextStreams = refreshed.map((incoming) => {
        const current = currentById.get(incoming.stream_id);
        if (!current) return incoming;

        let nextActive = current.active;
        if (incoming.active) {
          offlinePollCounts.delete(incoming.stream_id);
          nextActive = true;
        } else {
          const offlinePolls = (offlinePollCounts.get(incoming.stream_id) ?? 0) + 1;
          offlinePollCounts.set(incoming.stream_id, offlinePolls);
          // Preserve the last known online state for one transient poll.
          nextActive = current.active && offlinePolls < 2;
        }

        // Keep each existing row and its playback URLs stable. Replacing every
        // object here invalidates the dashboard's derived wall sources on
        // every poll and can make player components reconnect unnecessarily.
        const nextStatus = getStreamStatus(nextActive && !incoming.active ? current : incoming);
        if (current.active !== nextActive) current.active = nextActive;
        if (current.status !== nextStatus) current.status = nextStatus;
        return current;
      });

      // Only replace the collection when streams were actually added/removed.
      // Update status in place so unchanged players remain mounted.
      if (listChanged) allStreams = nextStreams;
    } catch (e) {
      console.warn('Failed to refresh stream status for the dashboard:', e);
    } finally {
      refreshingStreams = false;
    }
  }

  function streamForCamera(camera: Camera): StreamInfo | undefined {
    return allStreams.find((stream) =>
      stream.stream_id === camera.stream_id ||
      stream.stream_id === camera.id ||
      stream.camera_id === camera.id
    );
  }

  interface CameraProtocolDetail {
    Protocol: string;
    Available: boolean;
    Reason: string;
    PlayURL?: string;
    Backend?: string;
  }

  async function loadCameraPlayURLs(ids: string[], knownCameraIds?: ReadonlySet<string>) {
    const cameraIds = ids.filter((id) => knownCameraIds ? knownCameraIds.has(id) : cameraById.has(id));
    const results = await Promise.all(cameraIds.map(async (cameraId) => {
      try {
        const response = await apiRequest<{ protocols: CameraProtocolDetail[] }>(`/cameras/${cameraId}/protocols?quality=sub`);
        const urls: Record<string, string> = {};
        for (const protocol of response.protocols) {
          if (protocol.Available && protocol.PlayURL) {
            urls[protocol.Protocol] = protocol.PlayURL;
          }
        }
        return [cameraId, urls] as const;
      } catch (e) {
        console.warn(`Failed to load play URLs for ${cameraId}:`, e);
        return [cameraId, {}] as const;
      }
    }));

    const next: Record<string, Record<string, string>> = {};
    for (const [cameraId, urls] of results) {
      next[cameraId] = urls;
    }
    streamPlayURLs = next;
  }

  // Camera-scoped routes still work, but prefer the bound stream when known.
  function streamIdFor(cameraId: string): string {
    const cam = allCameras.find((c) => c.id === cameraId);
    return cam?.stream_id || cameraId;
  }

  function getStreamUrl(cameraId: string): string {
    const protocol = defaultProtocol === 'll-hls' ? 'll-hls' : 'hls';
    const fallback = protocol === 'll-hls'
      ? streamMediaURL(streamIdFor(cameraId), 'll-hls')
      : streamMediaURL(streamIdFor(cameraId), 'hls');
    return getCameraPlayURL(cameraId, protocol, fallback);
  }

  function getCameraPlayURL(cameraId: string, protocol: string, fallback = ''): string {
    const cameraUrls = streamPlayURLs[cameraId] || {};
    return cameraUrls[protocol] || fallback;
  }

  function getStreamPlayURL(stream: StreamInfo, protocol: string, fallback: string): string {
    return stream.play_urls?.find((play) => play.protocol === protocol)?.url || fallback;
  }

  function getGridClass(layout: GridLayout): string {
    return GRID_COLS_CLASS[layout];
  }

  function getCellClass(cameraId: string | null, slotIndex: number): string {
    if (expandedCameraId) return cameraId === expandedCameraId ? '' : 'hidden';
    // 6-screen: first slot spans 2x2
    if (gridLayout === 6 && slotIndex === 0) {
      return 'col-span-2 row-span-2';
    }
    return '';
  }

  function getStreamStatusBadge(stream: StreamInfo | undefined): { class: string; icon: any; text: string } {
    if (!stream) return { class: 'badge-neutral', icon: CirclePause, text: t('health.status.unknown') };
    const status = getStreamStatus(stream);
    const text = t(`streams.status.${status}`);
    if (status === 'online') return { class: 'badge-success', icon: CircleCheck, text };
    if (status === 'offline') return { class: 'badge-error', icon: WifiOff, text };
    return { class: 'badge-neutral', icon: CirclePause, text };
  }

  function isHlsSupported(camera: Camera): boolean {
    return getProtocolCapabilities(camera.protocol, protocolsMap).hls;
  }

  type CameraMode = 'wasm' | 'fmp4' | 'webrtc' | 'flv' | 'ws-flv' | 'hls' | 'snapshot' | 'unsupported';

  function videoMode(): CameraMode {
    if (defaultProtocol === 'wasm') return 'wasm';
    if (defaultProtocol === 'fmp4') return 'fmp4';
    if (defaultProtocol === 'webrtc') return 'webrtc';
    if (defaultProtocol === 'flv') return 'flv';
    if (defaultProtocol === 'ws-flv') return 'ws-flv';
    return 'hls';
  }

  function getCameraMode(camera: Camera): CameraMode {
    if (!isHlsSupported(camera)) {
      if (snapshotMgr.isUnsupported(camera.id)) return 'unsupported';
      return 'snapshot';
    }
    return videoMode();
  }

  function assignedUsesVideo(id: string): boolean {
    const cam = cameraById.get(id);
    if (cam) return isHlsSupported(cam);
    return streamById.has(id);
  }

  function streamPageURL(stream: StreamInfo, mode: CameraMode): string {
    const streamId = stream.stream_id;
    if (mode === 'flv') return getStreamPlayURL(stream, 'flv', streamMediaURL(streamId, 'flv'));
    if (mode === 'ws-flv') {
      return getStreamPlayURL(stream, 'ws-flv', '');
    }
    if (mode === 'wasm') return getStreamPlayURL(stream, 'wasm', streamMediaURL(streamId, 'ws'));
    // Use the same same-origin WHEP proxy as StreamDetail, avoiding
    // advertised upstream hosts that a browser cannot reach directly.
    if (mode === 'webrtc') return streamMediaURL(streamId, 'webrtc');
    if (mode === 'fmp4') return getStreamPlayURL(stream, 'fmp4', streamMediaURL(streamId, 'fmp4'));
    const protocol = defaultProtocol === 'll-hls' ? 'll-hls' : 'hls';
    const fallback = protocol === 'll-hls'
      ? streamMediaURL(streamId, 'll-hls')
      : streamMediaURL(streamId, 'hls');
    return getStreamPlayURL(stream, protocol, fallback);
  }

  // Preload WasmPlayer when any assigned cell would use 'wasm' mode
  $effect(() => {
    if (defaultProtocol === 'wasm' && assignedCameraIds.some(assignedUsesVideo)) {
      loadWasmPlayer();
    }
  });

  // Preload FMP4Player when any assigned cell would use 'fmp4' mode
  $effect(() => {
    if (defaultProtocol === 'fmp4' && assignedCameraIds.some(assignedUsesVideo)) {
      loadFMP4Player();
    }
  });

  // --- Expand / shrink ---

  function expandToHls(cameraId: string) {
    expandedCameraId = cameraId;
  }

  function shrinkToGrid() {
    expandedCameraId = null;
  }

  function handleFullscreenChange() {
    if (!document.fullscreenElement) {
      shrinkToGrid();
    }
  }
  function handleCellClick(camera: Camera) {
    if (expandedCameraId === camera.id) {
      shrinkToGrid();
      return;
    }
    if (isHlsSupported(camera)) {
      expandToHls(camera.id);
    }
  }
  function handleStreamClick(streamId: string) {
    if (expandedCameraId === streamId) {
      shrinkToGrid();
      return;
    }
    expandToHls(streamId);
  }
  function handleCellDblClick(camera: Camera) {
    if (expandedCameraId === camera.id) {
      shrinkToGrid();
    }
  }


  function closePtz() {
    ptzOpenIndex = -1;
  }

  function toggleTour() {
    if (tourOn) {
      tourOn = false;
      tourIndex = 0;
      shrinkToGrid();
      return;
    }
    if (assignedCameraIds.length < 2) {
      showToast(t('dashboard.tourNeedsTwoSources'), 'info');
      return;
    }
    tourIndex = 0;
    expandedCameraId = assignedCameraIds[0];
    tourOn = true;
  }

  $effect(() => {
    if (!tourOn) return;
    const ids = assignedCameraIds;
    if (ids.length < 2) {
      tourOn = false;
      shrinkToGrid();
      return;
    }
    const timer = window.setInterval(() => {
      tourIndex = (tourIndex + 1) % ids.length;
      expandedCameraId = ids[tourIndex];
    }, 8000);
    return () => window.clearInterval(timer);
  });

  function startInstantReplay(cameraId: string) {
    instantReplayId = cameraId;
  }

  function instantReplayUrl(cameraId: string): string {
    const end = new Date();
    const start = new Date(end.getTime() - 30 * 1000);
    return `/api/cameras/${encodeURIComponent(cameraId)}/playback/playlist.m3u8?start=${encodeURIComponent(start.toISOString())}&end=${encodeURIComponent(end.toISOString())}`;
  }


  // --- Lifecycle ---

  onMount(async () => {
    let cameras: Camera[] = [];
    let streams: StreamInfo[] = [];
    let cameraErr = '';
    let streamErr = '';
    const saved = await loadAccountLayout();
    void loadGBChannelNames().then(names => { gbNames = names; }).catch(e => console.warn('GB28181 name sync failed:', e));
    const camerasPromise = getDashboardCameras();
    // Protocol URL discovery is non-critical and can be slow for large walls.
    // It must not hold up first render or the camera-scoped WebRTC proxy.
    void camerasPromise.then((cameraList) => loadCameraPlayURLs(
      getAssignedIds(saved.slots.slice(0, saved.layout)),
      new Set(cameraList.filter((camera) => camera.enabled !== false).map((camera) => camera.id)),
    )).catch((reason) => {
      console.warn('Failed to load camera playback URLs:', reason);
    });
    const [cameraResult, streamResult, protocolResult, settingsResult] = await Promise.allSettled([
      camerasPromise,
      loadWallStreams(),
      listProtocols(),
      getStreamingSettings(),
    ]);
    if (cameraResult.status === 'fulfilled') {
      cameras = cameraResult.value.filter(c => c.enabled !== false);
    } else {
      cameraErr = cameraResult.reason instanceof Error ? cameraResult.reason.message : String(cameraResult.reason);
    }
    if (streamResult.status === 'fulfilled') {
      streams = streamResult.value;
    } else {
      streamErr = streamResult.reason instanceof Error ? streamResult.reason.message : String(streamResult.reason);
      console.warn('Failed to load streams for the dashboard:', streamResult.reason);
    }
    if (protocolResult.status === 'fulfilled' && protocolResult.value?.length) {
      protocolsMap = buildProtocolsMap(protocolResult.value);
    } else if (protocolResult.status === 'rejected') {
      console.warn('Failed to load protocol capabilities:', protocolResult.reason);
    }
    if (settingsResult.status === 'fulfilled' && settingsResult.value.default_protocol) {
      defaultProtocol = settingsResult.value.default_protocol;
    } else if (settingsResult.status === 'rejected') {
      console.warn('Failed to load streaming settings:', settingsResult.reason);
    }
    if (cameraErr && streamErr) {
      error = cameraErr;
    } else if (cameraErr) {
      console.warn('Failed to load cameras for the dashboard:', cameraErr);
    }
    allCameras = cameras;
    allStreams = streams;
    gridLayout = saved.layout;
    fit = saved.fit;
    // A source absent from the catalog may just be offline. Keep the assignment.
    slotAssignments = saved.slots;
    pendingGridLayout = gridLayout;
    pendingSlotAssignments = [...slotAssignments];
    // WS-FLV requires a server-provided play URL. Other modes have stable route fallbacks.
    loading = false;
    let catalogRefreshTicks = 0;
    streamStatusTimer = window.setInterval(() => {
      void refreshWallStreams();
      retryUnreadyGBPlayers();
      if (++catalogRefreshTicks % 3 === 0) {
        void loadGBChannelNames().then(names => { gbNames = names; }).catch(() => {});
      }
    }, 10000);
    if (dashboardDisposed) window.clearInterval(streamStatusTimer);
    document.addEventListener('fullscreenchange', handleFullscreenChange);

    // Page Visibility API: pause players when tab hidden, resume when visible
    const visibilityHandler = () => {
      tabVisible = !document.hidden;
    };
    document.addEventListener('visibilitychange', visibilityHandler);

    const stopEvents = subscribeNvrEvents({}, (ev: NvrEvent) => {
      if (!ev.camera_id) return;
      alarmFlash = { ...alarmFlash, [ev.camera_id]: Date.now() };
      window.setTimeout(() => {
        if (alarmFlash[ev.camera_id]) {
          const next = { ...alarmFlash };
          delete next[ev.camera_id];
          alarmFlash = next;
        }
      }, 4000);
    });

    // Intercept fetch to detect backend pressure (HTTP 503 → global cooldown)
    const originalFetch = window.fetch;
    window.fetch = async function (...args: Parameters<typeof fetch>): Promise<Response> {
      const response = await originalFetch.apply(this, args);
      if (response.status === 503) {
        reconnectCoordinator.reportBackendPressure();
      }
      return response;
    };


    return () => {
      document.removeEventListener('fullscreenchange', handleFullscreenChange);
      document.removeEventListener('visibilitychange', visibilityHandler);
      stopEvents();
      window.fetch = originalFetch;
      reconnectCoordinator.dispose();
    };
  });

  let prevVisibleIds: Set<string> = new Set();

  // React to assigned camera changes — init/teardown snapshot cameras
  $effect(() => {
    const ids = assignedCameraIds;
    const _loading = loading;
    if (_loading) return;

    const visibleIds = new Set(ids);

    for (const id of prevVisibleIds) {
      if (!visibleIds.has(id)) {
        snapshotMgr.stopRefresh(id);
      }
    }

    for (const id of ids) {
      if (prevVisibleIds.has(id)) continue;
      const cam = cameraById.get(id);
      if (!cam) continue;
      if (getCameraMode(cam) === 'snapshot') {
        snapshotMgr.startRefresh(id);
      }
    }

    prevVisibleIds = visibleIds;

    return () => {
      snapshotMgr.stopAll();
    };
  });
</script>

<svelte:window onkeydown={editorKey} />

{#snippet inactiveStream(stream: StreamInfo)}
  <div class="absolute inset-0 flex flex-col items-center justify-center gap-2 bg-black/85 px-4 text-center">
    {#if getStreamStatus(stream) === 'waiting'}
      <CirclePause size={26} class="text-white/60" />
      <p class="text-sm font-medium text-white">{t('streams.streamInactive')}</p>
      <p class="text-xs text-white/60">{t('streams.streamInactiveHint')}</p>
    {:else}
      <WifiOff size={26} class="text-amber-400" />
      <p class="text-sm font-medium text-white">{t('streams.streamOffline')}</p>
      <p class="text-xs text-white/60">{t('dashboard.streamOfflineAutoRestore')}</p>
    {/if}
  </div>
{/snippet}

<div class="h-full min-h-0 th-bg-primary">
  <section class="flex h-full min-h-0 flex-col px-3 sm:px-4 lg:px-6 py-3 sm:py-4" aria-label={t('dashboard.title')}>

    <!-- Header -->
    <div class="wall-toolbar flex items-center justify-between gap-2 mb-3 shrink-0">
      <h1 class="text-lg font-bold th-text-primary flex items-center gap-2">
        <Video size={20} class="text-accent" />
        {t('dashboard.title')}
      </h1>
      <div class="flex flex-wrap items-center gap-2">
        <div class="flex items-center gap-1 p-1 rounded-lg th-bg-tertiary border th-border" role="group" aria-label={t('dashboard.gridLayout')}>
          {#each LAYOUT_OPTIONS as layout}
            <button
              class="layout-btn px-2.5 py-1.5 text-xs font-medium rounded-md {currentLayout === layout ? 'layout-btn-active' : 'th-text-secondary hover:th-text-primary'}"
              onclick={() => changeLayout(layout)}
              disabled={loading || applyingLayout}
              aria-pressed={currentLayout === layout}
              title={t(`dashboard.layout${layout}`)}
            >{layout}</button>
          {/each}
        </div>
        {#if !configOpen}
          <button class="btn btn-sm {tourOn ? 'btn-primary' : 'btn-ghost'}" onclick={toggleTour}>
            {t('dashboard.tour')}
          </button>
        {/if}
        <button
          class="btn btn-sm {currentFit === 'cover' ? 'btn-primary' : 'btn-ghost'}"
          aria-pressed={currentFit === 'cover'}
          title={t('dashboard.fillPictureHint')}
          disabled={loading || applyingLayout}
          onclick={toggleFit}
        >{t('dashboard.fillPicture')}</button>
        {#if configOpen}
          <span class="text-xs th-text-secondary hidden lg:inline">{t('dashboard.placed')} {pendingVisibleSlots.filter(Boolean).length} / {pendingGridLayout}</span>
          <button class="btn btn-ghost btn-sm" disabled={!editHistory.length || applyingLayout} onclick={undo} aria-keyshortcuts="Control+Z Meta+Z">
            <Undo2 size={15} />{t('dashboard.undo')}
          </button>
          <button class="btn btn-outline btn-sm" disabled={applyingLayout} onclick={cancelConfig}>{t('common.cancel')}</button>
          <button class="btn btn-primary btn-sm" disabled={applyingLayout} onclick={applyLayoutConfig}>
            {#if applyingLayout}<Loader2 size={15} class="animate-spin" />{:else}<Check size={15} />{/if}
            {t('dashboard.applyLayout')}
          </button>
        {:else}
          <button class="btn btn-primary btn-sm" disabled={loading || !!error || !wallSources.length} onclick={() => openConfig()}>
            <LayoutGrid size={15} />{t('dashboard.editLayout')}
          </button>
        {/if}
      </div>
    </div>

    <!-- Loading state -->
    {#if loading}
      <div class="flex justify-center items-center h-64">
        <div class="flex flex-col items-center gap-3">
          <div class="spinner spinner-lg"></div>
          <span class="text-sm th-text-secondary">{t('common.loading')}</span>
        </div>
      </div>
    {:else if error}
      <div class="card p-8 text-center">
        <div class="th-color-danger mb-4 flex justify-center"><AlertCircle size={48} /></div>
        <h3 class="text-lg font-medium th-text-primary mb-2">{t('common.error')}</h3>
        <p class="th-text-secondary mb-4">{error}</p>
      </div>
    {:else if wallSources.length === 0}
      <div class="card p-8 sm:p-12 text-center">
        <div class="th-text-muted mb-4 flex justify-center"><VideoOff size={48} /></div>
        <h3 class="text-lg font-medium th-text-primary mb-2">{t('dashboard.noCameras')}</h3>
        <p class="th-text-secondary text-sm">{t('dashboard.noCamerasHint')}</p>
      </div>
    {:else}
      {#if !hasAnyAssignment && !configOpen}
        <div class="card px-4 py-3 mb-3 flex shrink-0 flex-wrap items-center justify-between gap-3">
          <p class="text-sm th-text-secondary">{t('dashboard.noAssignmentsHint')}</p>
          <button class="btn btn-primary text-sm px-3 py-1.5" onclick={() => openConfig(0)}>
            {t('dashboard.configureNow')}
          </button>
        </div>
      {/if}

      <div class="wall-workspace flex-1 min-h-0" class:editing={configOpen} inert={applyingLayout}>
      <div
        class="monitor-grid grid min-h-0 flex-1 gap-1 sm:gap-2 {expandedCameraId ? 'grid-cols-1' : getGridClass(currentLayout)}"
        class:fill-picture={currentFit === 'cover'}
        onexpand={(e: CustomEvent) => expandToHls(e.detail.cameraId)}
        onshrink={(e: CustomEvent) => shrinkToGrid()}
        onstatechange={onDashboardPlayerStateChange}
      >
        {#each visibleSlots as cameraId, slotIndex (playingKeys[slotIndex])}
          {@const previewStyle = configOpen ? cellPosition(previewKeys.indexOf(playingKeys[slotIndex])) : undefined}
          {@const camera = cameraId ? cameraById.get(cameraId) : null}
          {@const stream = cameraId && !camera ? streamById.get(cameraId) : undefined}
          {#if camera}
            {@const cameraStream = streamForCamera(camera)}
            {@const status = getStreamStatusBadge(cameraStream)}
            {@const mode = getCameraMode(camera)}
            {@const StatusIcon = status.icon}
            <!-- svelte-ignore a11y_click_events_have_key_events -->
            <!-- svelte-ignore a11y_no_static_element_interactions -->
            <div
              class="relative bg-black rounded-lg overflow-hidden group camera-grid-cell {getCellClass(cameraId, slotIndex)}"
              inert={configOpen} style={previewStyle}
              class:cell-expanded={expandedCameraId === camera.id}
              class:cell-alarm={!!alarmFlash[camera.id]}
              role="button"
              tabindex="0"
              aria-label="{cameraTitle(camera)} — {status.text}"
              onclick={() => handleCellClick(camera)}
              onkeydown={(e: KeyboardEvent) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); handleCellClick(camera); } }}
              ondblclick={() => handleCellDblClick(camera)}
            >
            {#if cameraStream && !cameraStream.active}
              {@render inactiveStream(cameraStream)}
            {:else if mode === 'snapshot'}
              <!-- Snapshot thumbnail mode (HTTP_JPEG cameras) -->
              {#if snapshotLoading[camera.id] && !snapshotUrls[camera.id]}
                <!-- Initial loading -->
                <div class="absolute inset-0 flex items-center justify-center bg-black/40">
                  <div class="flex flex-col items-center gap-2">
                    <Loader2 size={24} class="text-white animate-spin" />
                    <span class="text-white/70 text-xs">{t('common.loading')}</span>
                  </div>
                </div>
              {:else if snapshotUrls[camera.id]}
                <!-- Snapshot image -->
                <img
                  src={snapshotUrls[camera.id]}
                  alt={cameraTitle(camera)}
                  class="w-full h-full object-contain"
                />
                <!-- Transient error overlay (keeps last good image visible) -->
                {#if snapshotTransientErrors[camera.id]}
                  <div class="absolute inset-0 bg-black/30 flex items-center justify-center pointer-events-none">
                    <span class="text-white/50 text-xs">{t('dashboard.snapshotError')}</span>
                  </div>
                {/if}
              {:else if snapshotTransientErrors[camera.id]}
                <!-- Error with no previous image -->
                <div class="absolute inset-0 flex items-center justify-center">
                  <div class="flex flex-col items-center gap-2">
                    <ImageOff size={24} class="text-white/40" />
                    <span class="text-white/50 text-xs">{t('dashboard.snapshotError')}</span>
                  </div>
                </div>
              {/if}

              <!-- Camera name + status overlay -->
              <div class="absolute bottom-0 left-0 right-0 bg-gradient-to-t from-black/70 to-transparent px-3 py-2">
                <div class="flex items-center gap-2">
                  <span class="badge {status.class} text-[10px] px-1.5 py-0.5 flex items-center gap-1">

                    <StatusIcon size={10} />
                    {status.text}
                  </span>
                  <span class="text-white text-sm font-medium truncate">{cameraTitle(camera)}</span>
                </div>
              </div>

            {:else if mode === 'hls'}
              <VideoPlayer
                cameraId={camera.id}
                cameraName={cameraTitle(camera)}
                streamUrl={getStreamUrl(camera.id)}
                cameraProtocol={camera.protocol}
                protocol={defaultProtocol}
                expanded={expandedCameraId === camera.id}
                {tabVisible}
              />

            {:else if mode === 'webrtc'}
              <!-- Same immediate WHEP playback path as the single-camera page.
                   SIP EnsurePlay runs in parallel and never gates the player. -->
              <WebRTCPlayer
                cameraId={camera.id}
                cameraName={cameraTitle(camera)}
                expanded={expandedCameraId === camera.id}
                {tabVisible}
              />
              {#if isGB28181WallCamera(camera) && gbPlayStates[camera.id] === 'error'}
                <div class="absolute top-2 right-2 z-20 max-w-[80%] rounded bg-red-950/85 px-2 py-1.5 text-xs text-white/90 shadow-lg">
                  <span class="text-red-300">GB28181 点播请求失败</span>
                  <button
                    type="button"
                    class="ml-2 rounded bg-blue-600 px-2 py-0.5 text-white"
                    onclick={(event) => {
                      event.stopPropagation();
                      retryDashboardGBPlay(camera);
                    }}
                  >重试</button>
                </div>
              {/if}

            {:else if mode === 'flv' || mode === 'ws-flv'}
              <FlvPlayer
                cameraId={camera.id}
                cameraName={cameraTitle(camera)}
                streamUrl={getCameraPlayURL(camera.id, mode, mode === 'flv' ? streamMediaURL(streamIdFor(camera.id), 'flv') : '')}
                protocol={mode === 'ws-flv' ? 'ws-flv' : 'flv'}
                expanded={expandedCameraId === camera.id}
                {tabVisible}
              />
            {:else if mode === 'wasm'}
              {#if WasmPlayerComponent}
                {@const WasmPlayer = WasmPlayerComponent}
                <WasmPlayer
                  cameraId={camera.id}
                  cameraName={cameraTitle(camera)}
                    wsPath={getCameraPlayURL(camera.id, 'wasm', streamMediaURL(streamIdFor(camera.id), 'ws'))}
                  expanded={expandedCameraId === camera.id}
                  tabVisible={tabVisible}
                />
              {:else if wasmPlayerLoading}
                <div class="absolute inset-0 flex items-center justify-center bg-black/80">
                  <div class="flex flex-col items-center gap-2">
                    <div class="w-4 h-4 border-2 border-white/30 border-t-white/80 rounded-full animate-spin"></div>
                    <span class="text-white/50 text-xs">{t('dashboard.loadingWasmPlayer')}</span>
                  </div>
                </div>
              {:else}
                <div class="absolute inset-0 flex items-center justify-center bg-black/80">
                  <div class="flex flex-col items-center gap-2">
                    <AlertCircle size={20} class="text-red-400/60" />
                    <span class="text-white/50 text-xs">{t('dashboard.wasmPlayerLoadError')}</span>
                    <button class="text-xs text-white/40 underline" onclick={loadWasmPlayer}>{t('live.retry') || 'Retry'}</button>
                  </div>
                </div>
              {/if}

            {:else if mode === 'fmp4'}
              {#if FMP4PlayerComponent}
                {@const FMP4Player = FMP4PlayerComponent}
                <FMP4Player
                  cameraId={camera.id}
                  cameraName={cameraTitle(camera)}
                  streamUrl={getCameraPlayURL(camera.id, 'fmp4', streamMediaURL(streamIdFor(camera.id), 'fmp4'))}
                  expanded={expandedCameraId === camera.id}
                  tabVisible={tabVisible}
                />
              {:else if fmp4PlayerLoading}
                <div class="absolute inset-0 flex items-center justify-center bg-black/80">
                  <div class="flex flex-col items-center gap-2">
                    <div class="w-4 h-4 border-2 border-white/30 border-t-white/80 rounded-full animate-spin"></div>
                    <span class="text-white/50 text-xs">Loading fMP4 player...</span>
                  </div>
                </div>
              {:else}
                <div class="absolute inset-0 flex items-center justify-center bg-black/80">
                  <div class="flex flex-col items-center gap-2">
                    <AlertCircle size={20} class="text-red-400/60" />
                    <span class="text-white/50 text-xs">Failed to load fMP4 player</span>
                    <button class="text-xs text-white/40 underline" onclick={loadFMP4Player}>Retry</button>
                  </div>
                </div>
              {/if}

            {:else}
              <!-- Unsupported protocol (no snapshot, no HLS) -->
              <div class="absolute inset-0 flex items-center justify-center">
                <div class="flex flex-col items-center gap-2 text-center px-4">
                  <VideoOff size={24} class="text-white/40" />
                  <span class="text-white/50 text-xs">{t('live.notSupported')}</span>
                  <span class="text-white/30 text-[10px] font-mono">{camera.protocol}</span>
                </div>
              </div>
              <!-- Camera name overlay -->
              <div class="absolute bottom-0 left-0 right-0 bg-gradient-to-t from-black/70 to-transparent px-3 py-2">
                <div class="flex items-center gap-2">
                  <span class="badge badge-neutral text-[10px] px-1.5 py-0.5 flex items-center gap-1">
                    <CirclePause size={10} />
                    {t('live.notSupported')}
                  </span>
                  <span class="text-white text-sm font-medium truncate">{cameraTitle(camera)}</span>
                </div>
              </div>
            {/if}

            {#if instantReplayId === camera.id}
              <div class="absolute inset-0 z-20 bg-black flex flex-col">
                <div class="flex items-center justify-between px-2 py-1 th-bg-secondary text-xs">
                  <span>{t('dashboard.instantReplay')}</span>
                  <button class="btn btn-ghost btn-sm" onclick={(e) => { e.stopPropagation(); instantReplayId = null; }}>{t('common.close')}</button>
                </div>
                <video class="w-full flex-1 object-contain bg-black" controls autoplay src={instantReplayUrl(camera.id)}>
                  <track kind="captions" />
                </video>
              </div>
            {/if}

            <button
              class="absolute bottom-2 right-2 z-10 btn btn-ghost btn-sm bg-black/50 text-white opacity-0 group-hover:opacity-100"
              onclick={(e) => { e.stopPropagation(); startInstantReplay(camera.id); }}
              title={t('dashboard.instantReplay')}
            >
              <Play size={12} />
            </button>

            <!-- Streaming protocol badge -->
            {#if mode !== 'unsupported'}
              {@const protocolLabel = mode === 'wasm' ? 'WebCodecs' : mode === 'fmp4' ? 'fMP4' : mode === 'webrtc' ? 'WebRTC' : mode === 'flv' ? 'HTTP-FLV' : mode === 'ws-flv' ? 'WS-FLV' : mode === 'hls' ? (defaultProtocol === 'll-hls' ? 'LL-HLS' : 'HLS') : 'JPEG'}
              {@const protocolColor = mode === 'wasm' ? 'bg-cyan-500/60' : mode === 'fmp4' ? 'bg-teal-500/60' : mode === 'webrtc' ? 'bg-green-500/60' : mode === 'flv' ? 'bg-orange-500/60' : mode === 'ws-flv' ? 'bg-amber-500/60' : mode === 'hls' ? (defaultProtocol === 'll-hls' ? 'bg-purple-500/60' : 'bg-blue-500/60') : 'bg-gray-500/60'}
              <span class="absolute top-2 right-2 z-10 {protocolColor} text-white text-[10px] font-medium px-2 py-0.5 rounded-full pointer-events-none select-none">
                {protocolLabel}
              </span>
            {/if}

            <!-- Health indicator dot + status -->
            <span
              class="absolute top-2 left-2 z-10 flex items-center gap-1 bg-black/60 text-white text-[10px] font-medium px-1.5 py-0.5 rounded-full select-none"
              title={status.text}
            >
              <StatusIcon size={10} />
              {status.text}
            </span>

            <!-- PTZ Overlay for PTZ-capable cameras -->
            {#if ptzOpenIndex === slotIndex && getProtocolCapabilities(camera.protocol, protocolsMap).ptz}
              <div
                class="absolute top-2 left-2 z-10"
                onclick={(e: MouseEvent) => { e.stopPropagation(); }}
              >
                <div class="relative">
                  <button
                    class="absolute -top-1.5 -right-1.5 z-20 p-0.5 rounded-full bg-black/70 text-white/80 hover:text-white hover:bg-black/90 transition-all"
                    onclick={(e: MouseEvent) => { e.stopPropagation(); closePtz(); }}
                    aria-label={t('common.close')}
                  >
                    <X size={12} />
                  </button>
                  <PtzControl cameraId={camera.id} enabled={true} protocol={camera.protocol} />
                </div>
              </div>
            {/if}
            </div>
          {:else if stream}
            {@const mode = videoMode()}
            {@const title = streamTitle(stream)}
            {@const mediaURL = streamPageURL(stream, mode)}
            {@const status = getStreamStatusBadge(stream)}
            <!-- svelte-ignore a11y_click_events_have_key_events -->
            <!-- svelte-ignore a11y_no_static_element_interactions -->
            <div
              class="relative bg-black rounded-lg overflow-hidden group camera-grid-cell {getCellClass(cameraId, slotIndex)}"
              inert={configOpen} style={previewStyle}
              class:cell-expanded={expandedCameraId === stream.stream_id}
              role="button"
              tabindex="0"
              aria-label={title}
              onclick={() => handleStreamClick(stream.stream_id)}
              onkeydown={(e: KeyboardEvent) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); handleStreamClick(stream.stream_id); } }}
              ondblclick={() => { if (expandedCameraId === stream.stream_id) shrinkToGrid(); }}
            >
              {#if !stream.active}
                {@render inactiveStream(stream)}
              {:else if mode === 'hls'}
                <VideoPlayer
                  cameraId={stream.stream_id}
                  cameraName={title}
                  showNameBar={false}
                  streamUrl={mediaURL}
                  cameraProtocol="stream"
                  protocol={defaultProtocol}
                  expanded={expandedCameraId === stream.stream_id}
                  {tabVisible}
                />
              {:else if mode === 'webrtc'}
                <WebRTCPlayer
                  cameraId={stream.stream_id}
                  cameraName={title}
                  showNameBar={false}
                  whepUrl={mediaURL}
                  expanded={expandedCameraId === stream.stream_id}
                  {tabVisible}
                />
              {:else if mode === 'flv' || mode === 'ws-flv'}
                <FlvPlayer
                  cameraId={stream.stream_id}
                  cameraName={title}
                  showNameBar={false}
                  streamUrl={mediaURL}
                  protocol={mode === 'ws-flv' ? 'ws-flv' : 'flv'}
                  expanded={expandedCameraId === stream.stream_id}
                  {tabVisible}
                />
              {:else if mode === 'wasm'}
                {#if WasmPlayerComponent}
                  {@const WasmPlayer = WasmPlayerComponent}
                  <WasmPlayer
                    cameraId={stream.stream_id}
                    cameraName={title}
                    showNameBar={false}
                    wsPath={mediaURL}
                    expanded={expandedCameraId === stream.stream_id}
                    {tabVisible}
                  />
                {:else if wasmPlayerLoading}
                  <div class="absolute inset-0 flex items-center justify-center bg-black/80">
                    <span class="text-white/50 text-xs">{t('dashboard.loadingWasmPlayer')}</span>
                  </div>
                {:else}
                  <div class="absolute inset-0 flex items-center justify-center bg-black/80">
                    <span class="text-white/50 text-xs">{t('dashboard.wasmPlayerLoadError')}</span>
                  </div>
                {/if}
              {:else if mode === 'fmp4'}
                {#if FMP4PlayerComponent}
                  {@const FMP4Player = FMP4PlayerComponent}
                  <FMP4Player
                    cameraId={stream.stream_id}
                    cameraName={title}
                    streamUrl={mediaURL}
                    expanded={expandedCameraId === stream.stream_id}
                    {tabVisible}
                  />
                {:else if fmp4PlayerLoading}
                  <div class="absolute inset-0 flex items-center justify-center bg-black/80">
                    <span class="text-white/50 text-xs">{t('common.loading')}</span>
                  </div>
                {:else}
                  <div class="absolute inset-0 flex items-center justify-center bg-black/80">
                    <span class="text-white/50 text-xs">{t('common.error')}</span>
                  </div>
                {/if}
              {/if}
              <div class="absolute bottom-0 left-0 right-0 bg-gradient-to-t from-black/70 to-transparent px-3 py-2 pointer-events-none">
                <div class="flex items-center gap-2">
                  <span class="badge {status.class} text-[10px] px-1.5 py-0.5">
                    {status.text}
                  </span>
                  <span class="text-white text-sm font-medium truncate">{title}</span>
                </div>
              </div>
            </div>
          {:else if !expandedCameraId && !configOpen}
            <!-- Empty slot placeholder -->
            <!-- svelte-ignore a11y_click_events_have_key_events -->
            <button
              type="button"
              class="empty-slot min-h-0 min-w-0 overflow-hidden {getCellClass(cameraId, slotIndex)} rounded-lg border-2 border-dashed th-border flex flex-col items-center justify-center gap-2 transition-colors hover:border-[var(--color-primary)] hover:bg-[var(--bg-tertiary)]"
              onclick={() => openConfig(slotIndex)}
              aria-label={t('dashboard.assignSlot', { index: slotIndex + 1 })}
            >
              <Plus size={20} class="th-text-muted" />
              <span class="hidden sm:inline text-xs th-text-muted">{t('dashboard.assignSlot', { index: slotIndex + 1 })}</span>
            </button>
          {/if}
        {/each}
        {#if configOpen}
          {#each pendingVisibleSlots as id, index}
            {@const source = id ? editorById.get(id) : undefined}
            {@const title = source?.name ?? id ?? t('dashboard.emptySlot')}
            {@const live = source && playingKeys.includes(previewKeys[index])}
            {@const slot = t('dashboard.slot', { index: index + 1 })}
            <div class="edit-tile" class:empty={!id} class:selected={editingSlotIndex === index}
              class:drop-target={dropIndex === index} style={cellPosition(index)}>
              <button
                class="tile-target" class:pending={!!id && !live}
                aria-label={slot + ' · ' + title} aria-pressed={editingSlotIndex === index}
                onclick={() => editingSlotIndex = index}
                draggable={!!id}
                ondragstart={(event) => startDrag(event, { from: index })}
                ondragend={endDrag}
                ondragover={(event) => {
                  if (!drag) return;
                  event.preventDefault();
                  dropIndex = index;
                }}
                ondragleave={() => dropIndex = -1}
                ondrop={(event) => drop(event, index)}
              >
                <span class="tile-number">
                  {#if source}<span class="tile-status" class:online={source.online}></span>{/if}
                  {String(index + 1).padStart(2, '0')}
                </span>
                {#if !id}
                  <span class="add-icon"><Plus size={18} /></span>
                  <span class="tile-hint">{editingSlotIndex === index ? t('dashboard.chooseSource') : t('dashboard.addView')}</span>
                {:else}
                  {#if !live}<Video size={20} />{/if}
                  <span class="tile-caption truncate">{title}</span>
                {/if}
              </button>
              {#if id}
                <button class="tile-remove" aria-label={t('dashboard.clearSlot') + ' · ' + slot}
                  title={t('dashboard.clearSlot')} onclick={() => assign(index, null)}><X size={15} /></button>
              {/if}
            </div>
          {/each}
        {/if}
      </div>
      {#if configOpen}
        <p class="wall-hint text-xs th-text-secondary">{t('dashboard.editHint')}</p>
        <WallSourcePanel
          sources={editorSources} slots={pendingVisibleSlots} selected={editingSlotIndex}
          bind:autoAdvance
          onassign={(id) => assign(editingSlotIndex, id)}
          onfill={fillEmpty} ondrag={(event, id) => startDrag(event, { source: id })} onend={endDrag}
        />
      {/if}
      </div>
    {/if}
  </section>
</div>

<style>
  .monitor-grid {
    /* Share the available height, including gaps, without intrinsic video sizing. */
    grid-auto-rows: minmax(0, 1fr);
  }

  .fill-picture :global(.object-contain) {
    object-fit: cover;
  }

  /* Grid cell expand/shrink transitions */
  .camera-grid-cell {
    min-width: 0;
    min-height: 0;
    transition: opacity var(--duration-normal) var(--ease-out),
                transform var(--duration-normal) var(--ease-out);
  }

  /* Subtle hover lift on grid cells */
  .camera-grid-cell:not(.hidden):hover {
    opacity: 0.92;
  }

  /* Fade-in + scale-up when a cell expands */
  .cell-expanded {
    animation: cell-expand var(--duration-normal) var(--ease-out);
  }

  .cell-alarm {
    box-shadow: inset 0 0 0 3px var(--color-danger);
    animation: alarm-pulse 0.8s ease-in-out infinite;
  }

  @keyframes alarm-pulse {
    0%, 100% { box-shadow: inset 0 0 0 3px var(--color-danger); }
    50% { box-shadow: inset 0 0 0 3px transparent; }
  }

  @keyframes cell-expand {
    from {
      opacity: 0.3;
      transform: scale(0.96);
    }
    to {
      opacity: 1;
      transform: scale(1);
    }
  }

  .layout-btn-active {
    background: var(--color-primary);
    color: white;
  }

  .wall-workspace {
    display: grid;
    grid-template: minmax(0, 1fr) / minmax(0, 1fr);
  }
  .wall-workspace.editing {
    grid-template: minmax(0, 1fr) auto / minmax(0, 1fr) clamp(270px, 23vw, 340px);
    gap: 10px 16px;
  }
  .editing .camera-grid-cell { isolation: isolate; container-type: size; }
  /* Inert players keep their video, but edit tiles own the corner controls and title. */
  .editing .camera-grid-cell :global(.absolute.top-2),
  .editing .camera-grid-cell :global(.absolute.bottom-0) { display: none; }
  .tile-caption {
    position: absolute;
    inset: auto 0 0;
    text-align: left;
    padding: 18px 10px 8px;
    background: linear-gradient(transparent, rgb(0 0 0 / .8));
    font-weight: 500;
  }
  .tile-status {
    display: inline-block;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--color-warning);
    margin-right: 3px;
    vertical-align: middle;
  }
  .tile-status.online { background: var(--color-success); }
  .wall-hint { grid-area: 2 / 1; }
  .edit-tile {
    min-height: 0;
    min-width: 0;
    position: relative;
    z-index: 1;
    overflow: hidden;
    border-radius: .5rem;
    container-type: size;
  }
  .tile-target {
    width: 100%;
    height: 100%;
    display: flex;
    flex-direction: column;
    justify-content: center;
    align-items: center;
    gap: 7px;
    font-size: 12px;
    color: white;
    border: 2px solid transparent;
    border-radius: inherit;
    cursor: grab;
    user-select: none;
  }
  .tile-target :global(*) { pointer-events: none; }
  .tile-target.pending { background: var(--bg-elevated, #111); color: var(--text-secondary); }
  .pending .tile-caption { color: white; background: linear-gradient(transparent, rgb(0 0 0 / .85)); }
  .empty .tile-target {
    cursor: pointer;
    color: var(--text-secondary);
    background: var(--bg-secondary);
    border: 1px dashed var(--border-hover);
  }
  .empty.selected .tile-target {
    background: color-mix(in srgb, var(--color-primary) 10%, var(--bg-primary));
    color: var(--color-primary);
  }
  .tile-target:hover, .selected .tile-target, .drop-target .tile-target, .tile-target:focus-visible {
    border: 2px solid var(--color-primary);
  }
  .drop-target .tile-target { box-shadow: inset 0 0 0 100vmax #8b5cf638; }
  .tile-number, .tile-remove {
    position: absolute;
    top: 7px;
    background: #101827cc;
    color: white;
    border-radius: 6px;
  }
  .tile-number { left: 7px; padding: 3px 7px; font-size: 11px; font-weight: 600; }
  .tile-remove { right: 7px; padding: 5px; cursor: pointer; }
  .tile-remove:hover { background: var(--color-danger); }
  .empty:not(.selected) .tile-number { color: var(--text-secondary); background: transparent; }
  .add-icon { padding: 7px; border-radius: 50%; background: var(--bg-tertiary); }
  .selected .tile-number, .selected .add-icon { background: var(--color-primary); color: white; }
  @container (max-height: 95px) or (max-width: 125px) {
    .tile-caption { padding: 8px 5px 4px; font-size: 10px; }
    .editing .camera-grid-cell :global(.absolute.inset-0.flex) { display: none; }
    .tile-hint, .pending :global(svg) { display: none; }
    .tile-number, .tile-remove { top: 2px; font-size: 10px; padding: 2px; }
    .tile-number { left: 2px; }
    .tile-remove { right: 2px; }
    .add-icon { padding: 2px; }
    .tile-target.pending { font-size: 10px; }
  }
  @media (max-width: 1100px) {
    .wall-toolbar { flex-wrap: wrap; }
  }
  @media (max-width: 760px) {
    .wall-toolbar h1, .wall-hint { display: none; }
    .wall-workspace.editing {
      grid-template: minmax(140px, 1fr) minmax(240px, 43%) / minmax(0, 1fr);
      overflow-y: auto;
    }
  }

  .empty-slot {
    background: var(--bg-secondary);
  }

</style>
