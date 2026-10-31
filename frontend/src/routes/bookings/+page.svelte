<script lang="ts">
	import { onMount } from 'svelte';
	import { onResume } from '$lib/refresh';
	import {
		api,
		teamApi,
		reassignErrorText,
		cancelErrorText,
		isTeamCopy,
		AREA_LABELS,
		type Attendance,
		type Booking,
		type EventType,
		type ReassignCandidate,
		type WhatsAppNotice
	} from '$lib/api';
	import { currentUser } from '$lib/stores';
	import { prefs, fmtDateTime, fmtTime, fmtShortWhen, displayZone, dayKeyInZone } from '$lib/prefs';
	import { countdown } from '$lib/countdown';
	import {
		fmtCardWhen,
		noticeDots,
		bookingChips,
		historyFilterParams,
		HISTORY_FILTER_LABELS,
		NOTICE_KIND_LABELS,
		NOTICE_STATUS_LABELS,
		type ChipKind,
		type DotTone,
		type HistoryFilter
	} from '$lib/booking-card';
	import { initials } from '$lib/nav';
	import { Button } from '$lib/components/ui/button';
	import { Badge } from '$lib/components/ui/badge';
	import * as Avatar from '$lib/components/ui/avatar';
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import SlidersHorizontalIcon from '@lucide/svelte/icons/sliders-horizontal';
	import CalendarClockIcon from '@lucide/svelte/icons/calendar-clock';
	import UserRoundIcon from '@lucide/svelte/icons/user-round';
	import * as Select from '$lib/components/ui/select';
	import { DatePicker } from '$lib/components/ui/date-picker';
	import { ConfirmDialog } from '$lib/components/ui/confirm-dialog';
	import { Label } from '$lib/components/ui/label';
	import { Textarea } from '$lib/components/ui/textarea';
	import * as Dialog from '$lib/components/ui/dialog';
	import { toast } from 'svelte-sonner';

	let items: Booking[] = $state([]);
	let loading = $state(true);
	let error = $state('');

	// Members (mentors, support staff) see only their own hosted bookings. The owner and
	// admins supervise, so they can switch to the workspace-wide view (?scope=all). Must
	// match parseBookingListFilter in booking_handler.go (the retired "support" desk tier
	// no longer widens it).
	const canSeeAll = $derived($currentUser?.is_admin ?? false);

	// Fork: the owner and admins open on "Todas las reservas" unless they chose otherwise;
	// the choice is remembered per user in this browser (staff may share one). Storage can
	// be blocked (private mode, policies), so every access is guarded: no stored value just
	// means the default. The layout mounts pages only once currentUser is set.
	function initialScope(): 'mine' | 'all' {
		if (!$currentUser?.is_admin) return 'mine';
		try {
			const v = localStorage.getItem(`agenda.bookings.scope.${$currentUser.id}`);
			if (v === 'mine' || v === 'all') return v;
		} catch { /* storage unavailable: use the default */ }
		return 'all';
	}
	function rememberScope(s: 'mine' | 'all') {
		if (!$currentUser) return;
		try { localStorage.setItem(`agenda.bookings.scope.${$currentUser.id}`, s); } catch { /* not remembered, harmless */ }
	}
	let scope = $state<'mine' | 'all'>(initialScope());

	// Filtering, sorting and paging all happen in SQL now. They used to happen here,
	// over a response that contained every booking the user could see - which meant
	// the page got slower with every booking ever made, and the server did unbounded
	// work to render 25 rows.
	let timeFilter = $state<'upcoming' | 'past'>('upcoming');
	let fEventType = $state('');
	let fHost = $state('');
	let fTeam = $state('');
	// Fork: the history's own filter (Pasadas only): Todas / Concluidas / Canceladas /
	// Reprogramadas. Próximas holds confirmed sessions only, so it has none.
	let fHistory = $state<HistoryFilter>('');
	// Fork: 'mentoria' | 'soporte', derived server-side from the booking's type.
	let fArea = $state('');

	const PAGE_SIZE = 25;
	let offset = $state(0);
	let counts = $state({ upcoming: 0, past: 0 });
	// The tab in view pages by its own count (the server counts it with every filter).
	const total = $derived(timeFilter === 'past' ? counts.past : counts.upcoming);

	// Options for the filter selects, fetched once. label = what the option reads (each
	// template says it covers everyone of its área: the server expands its slug to the
	// template plus all its copies).
	let eventTypes = $state<{ slug: string; name: string; label: string }[]>([]);
	let members = $state<{ id: string; name: string }[]>([]);
	let teams = $state<{ id: string; name: string }[]>([]);

	const historyFilter = $derived(timeFilter === 'past' ? fHistory : '');
	const hasFilters = $derived(!!(fEventType || fHost || fTeam || historyFilter || fArea));
	// Fork: on a phone the selects fold behind "Filtros"; the badge says how many are set.
	const activeFilterCount = $derived([fEventType, fHost, fTeam, historyFilter, fArea].filter(Boolean).length);
	let filtersOpen = $state(false);
	const pageStart = $derived(total === 0 ? 0 : offset + 1);
	const pageEnd = $derived(Math.min(offset + items.length, total));
	const eventTypeName = $derived(
		(slug: string) => eventTypes.find((e) => e.slug === slug)?.name ?? slug
	);

	let reschedulingId = $state<string | null>(null);
	let reschedulingSlug = $state('');
	let rescheduleDate = $state('');
	let slots: { start: string; end: string }[] = $state([]);
	let slotsLoading = $state(false);
	let slotsError = $state('');
	let selectedSlot = $state('');
	let rescheduling = $state(false);
	let rescheduleError = $state('');

	type AnswerItem = { label: string; type: string; value: string };
	let expandedId = $state<string | null>(null);
	let answersCache: Record<string, AnswerItem[]> = $state({});
	let answersLoading: Record<string, boolean> = $state({});
	// A failed request is NOT cached as "no answers": to a supervisor that reads as "the
	// client answered nothing". It shows an error with a retry instead.
	let answersFailed: Record<string, boolean> = $state({});

	async function loadAnswers(id: string) {
		answersLoading[id] = true;
		answersFailed[id] = false;
		try {
			const res = await api.get<{ items: AnswerItem[] }>(`/v1/bookings/${id}/answers`);
			answersCache[id] = res.items ?? [];
		} catch {
			answersFailed[id] = true;
		}
		answersLoading[id] = false;
	}

	async function toggleExpand(id: string) {
		// "Reprogramar" and its way out live in the details: closing them (or opening another
		// card's) also closes a half-done reschedule, which would otherwise stay open with no
		// visible "Cancelar" and keep the page's auto-refresh paused.
		if (reschedulingId && reschedulingId !== (expandedId === id ? null : id)) reschedulingId = null;
		if (expandedId === id) { expandedId = null; return; }
		expandedId = id;
		if (answersCache[id] === undefined && !answersLoading[id]) await loadAnswers(id);
	}

	function query(): string {
		const p = new URLSearchParams();
		if (scope === 'all' && canSeeAll) p.set('scope', 'all');
		// Fork: Pasadas is the history (ended + cancelled at any date, when=history), most
		// recent first by when each entered it; Próximas the live confirmed ones, soonest
		// first. Server-side: sorting a page in the browser would only ever sort that page.
		p.set('when', timeFilter === 'past' ? 'history' : 'upcoming');
		p.set('order', timeFilter === 'past' ? 'desc' : 'asc');
		// Fork: the tab labels by the tabs' definitions on both tabs (without it when=upcoming
		// keeps upstream's counts, which API-key callers rely on).
		p.set('tabs', '1');
		if (fEventType) p.set('event_type', fEventType);
		if (fHost) p.set('host', fHost);
		if (fTeam) p.set('team', fTeam);
		if (fArea) p.set('area', fArea);
		for (const [k, v] of Object.entries(historyFilterParams(historyFilter))) p.set(k, v);
		p.set('limit', String(PAGE_SIZE));
		p.set('offset', String(offset));
		return p.toString();
	}

	// Filter changes can outrun their responses: pick an event type, then a status a
	// moment later, and the slower first reply would otherwise land last and overwrite
	// the newer one. Only the most recent request is allowed to apply.
	let loadSeq = 0;

	async function load() {
		const seq = ++loadSeq;
		try {
			const res = await api.get<{
				items: Booking[];
				total: number;
				counts: { upcoming: number; past: number };
			}>(`/v1/bookings?${query()}`);
			if (seq !== loadSeq) return;
			items = res.items ?? [];
			counts = res.counts ?? { upcoming: 0, past: 0 };
			error = '';

			// The current page can fall off the end of the result set: cancel the only
			// booking on the last page and offset now points past it, which renders an
			// empty table under a "Showing 26-25 of 25" label with Next still enabled.
			// Step back to the last real page instead. offset > 0 bounds the recursion.
			if (items.length === 0 && offset > 0 && total > 0) {
				offset = Math.max(0, (Math.ceil(total / PAGE_SIZE) - 1) * PAGE_SIZE);
				await load();
				return;
			}
		} catch (e: any) {
			if (seq !== loadSeq) return;
			error = e.message;
		} finally {
			if (seq === loadSeq) loading = false;
		}
	}

	// Any change to what is being asked for starts again at the first page - staying on
	// page 3 of a filter that now matches four things shows an empty table.
	async function reload() {
		offset = 0;
		loading = true;
		await load();
	}

	async function setScope(s: 'mine' | 'all') {
		if (scope === s) return;
		scope = s;
		rememberScope(s);
		// Host, team and área only mean anything across the workspace.
		if (s === 'mine') { fHost = ''; fTeam = ''; fArea = ''; }
		await reload();
	}

	async function setTimeFilter(t: 'upcoming' | 'past') {
		if (timeFilter === t) return;
		timeFilter = t;
		if (t === 'upcoming') fHistory = ''; // the history's filter does not exist there
		await reload();
	}

	function clearFilters() {
		fEventType = fHost = fTeam = fArea = '';
		fHistory = '';
		reload();
	}

	async function goTo(newOffset: number) {
		offset = Math.max(0, newOffset);
		loading = true;
		await load();
	}

	// Filter options. Failures are silent: a missing dropdown is a smaller problem than
	// an error banner over a working table, and members can't list users anyway.
	async function loadFilterOptions() {
		const opts = new Map<string, { slug: string; name: string; label: string }>();
		const templateLabel = (kind: string | undefined, name: string) =>
			kind === 'mentoria_template' ? `${name} (todos los mentores)`
				: kind === 'soporte_template' ? `${name} (todo el personal de soporte)`
					: name;
		// The four lists are independent: ask for them at once (members cannot list users or
		// the team settings; those failures only leave their dropdown empty).
		const [etRes, tsRes, usersRes, teamsRes] = await Promise.allSettled([
			api.get<{ items: EventType[] }>('/v1/event-types'),
			canSeeAll ? teamApi.getSettings() : Promise.reject(new Error('not an admin')),
			canSeeAll ? api.get<{ id: string; name: string }[]>('/v1/users') : Promise.reject(new Error('not an admin')),
			canSeeAll ? api.get<{ items: { id: string; name: string }[] }>('/v1/teams') : Promise.reject(new Error('not an admin'))
		]);
		if (etRes.status === 'fulfilled') {
			const res = etRes.value;
			for (const et of res.items ?? []) {
				const kind = et.team?.kind;
				if (isTeamCopy(kind)) {
					// Copies never get an option of their own. A person's copy stands for the
					// template (same name, and the server narrows it to what they host); the
					// owner's list holds every copy, and they all collapse into the template.
					const slug = et.team?.template_slug;
					if (slug && !opts.has(slug)) {
						const name = et.team?.template_name || et.name;
						opts.set(slug, { slug, name, label: name });
					}
					continue;
				}
				opts.set(et.slug, { slug: et.slug, name: et.name, label: templateLabel(kind, et.name) });
			}
		} /* else: leave the dropdown empty */
		eventTypes = [...opts.values()];
		if (!canSeeAll) return;
		// An admin who is not the owner lists only their own/hosted types; the team's two
		// predefined types come from the team settings so they can filter by them too.
		if (tsRes.status === 'fulfilled') {
			const ts = tsRes.value;
			if (ts.mentoria_template) {
				const t = ts.mentoria_template;
				opts.set(t.slug, { slug: t.slug, name: t.name, label: templateLabel('mentoria_template', t.name) });
			}
			if (ts.soporte_template) {
				const t = ts.soporte_template;
				opts.set(t.slug, { slug: t.slug, name: t.name, label: templateLabel('soporte_template', t.name) });
			}
			eventTypes = [...opts.values()];
		} /* else: the own/hosted options stay */
		// /v1/users returns a bare array, not an { items } envelope like the others.
		// Archived members are excluded by default, which is what we want here.
		if (usersRes.status === 'fulfilled') members = usersRes.value ?? [];
		if (teamsRes.status === 'fulfilled') teams = teamsRes.value.items ?? [];
	}

	// Refresh re-fetches in place (no full-page "Loading…" flash) — just spins the button.
	let refreshing = $state(false);
	async function refresh() {
		if (refreshing) return;
		refreshing = true;
		error = '';
		await load();
		refreshing = false;
	}

	onMount(() => {
		load();
		loadFilterOptions();
		// Owner report (30 Sep 2026): nothing changed without a reload. Coming back to the
		// tab, and every minute while it is visible, the page being viewed is asked again in
		// place (same filters and page, no "Cargando…") - unless a dialog is open.
		const stopReload = onResume(
			() => {
				if (loading || refreshing || confirmOpen || passOpen || reschedulingId) return;
				return load();
			},
			{ minIntervalMs: 5_000, everyMs: 60_000 }
		);
		// The countdowns' clock: every 30 s while the tab is visible, and at once when it
		// becomes visible again (a hidden tab does not tick). Only `now` changes, so the
		// pills update in place.
		const stopClock = onResume(() => { now = Date.now(); }, { minIntervalMs: 0, everyMs: 30_000 });
		return () => { stopReload(); stopClock(); };
	});

	// ── Fork: the countdown, only for the person who attends (owner, 30 Sep 2026) ──
	let now = $state(Date.now());
	function hostCountdown(b: Booking) {
		if (b.status !== 'confirmed' || !$currentUser || b.host_id !== $currentUser.id) return null;
		return countdown(b.start_at, b.end_at, now);
	}
	const COUNTDOWN_CLS = {
		live: 'border-green-200 bg-green-50 text-green-800 dark:border-green-900 dark:bg-green-950/40 dark:text-green-300',
		soon: 'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300',
		later: 'border-border bg-muted/40 text-foreground/80'
	};
	const DOT_CLS: Record<DotTone, string> = {
		ok: 'bg-green-500',
		wait: 'bg-amber-400',
		bad: 'bg-red-500',
		off: 'bg-muted-foreground/30'
	};

	// The whole short card opens and closes its details, except a tap on a real control
	// inside it (the "Ver detalles" button handles itself).
	function onCardClick(e: MouseEvent, id: string) {
		if ((e.target as HTMLElement | null)?.closest('button, a, input, textarea, select')) return;
		// Selecting text with the mouse is not a tap.
		if (window.getSelection()?.toString()) return;
		toggleExpand(id);
	}

	let confirmOpen = $state(false);
	let pendingCancelId = $state<string | null>(null);
	let pendingCancelName = $state('');
	// Their own session: the person who attends is the one cancelling, and nobody is told
	// about their own action (fork_host_notices.go hostCancelNoticeFor) - only the client.
	let pendingCancelMine = $state(false);
	// Required here (owner, 31 Oct 2026: the client must be told WHY), sent as typed: it
	// reaches the client in the cancellation e-mail and in the WhatsApp {motivo}, and the
	// person who attends in theirs. At least 3 letters, as on the manage page. The API and
	// MCP keep it optional (upstream's contract).
	let cancelReason = $state('');
	const CANCEL_REASON_MIN = 3;
	const cancelReasonOk = $derived(cancelReason.trim().length >= CANCEL_REASON_MIN);

	function requestCancel(b: Booking) {
		pendingCancelId = b.id;
		pendingCancelName = b.attendees?.[0]?.name ?? '';
		pendingCancelMine = !!$currentUser && b.host_id === $currentUser.id;
		cancelReason = '';
		confirmOpen = true;
	}

	async function cancel() {
		const id = pendingCancelId;
		if (!id || !cancelReasonOk) return;
		try {
			await api.post(`/v1/bookings/${id}/cancel`, { reason: cancelReason.trim() });
			toast.success('Reunión cancelada. Se avisó con el motivo y los avisos pendientes se detuvieron.');
			await load();
		} catch (e: unknown) {
			toast.error(cancelErrorText(e));
		} finally {
			confirmOpen = false;
			pendingCancelId = null;
		}
	}

	// A confirmed meeting that has not started yet: the only kind worth cancelling.
	function cancellable(b: Booking) {
		return b.status === 'confirmed' && new Date(b.start_at).getTime() > Date.now();
	}

	// Who may cancel it from here: the owner and admins any; anyone else only the sessions
	// they attend (the server's Cancel is keyed on host_id - a Group seat would 404).
	function canCancel(b: Booking) {
		return cancellable(b) && (canSeeAll || (!!$currentUser && b.host_id === $currentUser.id));
	}

	// ── Fork: the four WhatsApp notices of each booking (GET /v1/bookings "whatsapp") ──
	const NOTICE_LABELS = NOTICE_KIND_LABELS;
	const NOTICE_STATES: Record<WhatsAppNotice['status'], { label: string; cls: string }> = {
		sent: { label: NOTICE_STATUS_LABELS.sent, cls: 'border-green-200 bg-green-50 text-green-800 dark:border-green-900 dark:bg-green-950/40 dark:text-green-300' },
		pending: { label: NOTICE_STATUS_LABELS.pending, cls: 'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300' },
		sending: { label: NOTICE_STATUS_LABELS.sending, cls: 'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300' },
		failed: { label: NOTICE_STATUS_LABELS.failed, cls: 'border-red-200 bg-red-50 text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300' },
		cancelled: { label: NOTICE_STATUS_LABELS.cancelled, cls: 'border-border bg-muted/50 text-muted-foreground line-through decoration-1' },
		missed: { label: NOTICE_STATUS_LABELS.missed, cls: 'border-red-200 bg-red-50 text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300' },
		unknown: { label: NOTICE_STATUS_LABELS.unknown, cls: 'border-dashed border-border bg-background text-muted-foreground' },
		not_applicable: { label: NOTICE_STATUS_LABELS.not_applicable, cls: 'border-dashed border-border bg-background text-muted-foreground' }
	};

	// Short "when" for a notice, in the profile's zone like every other time on this page:
	// "hoy 07:00", "mañana 07:00", or "30/09 07:00" (fmtShortWhen in $lib/prefs).
	function shortWhen(iso?: string): string {
		return fmtShortWhen(iso, $prefs);
	}

	function noticeDetail(n: WhatsAppNotice): string {
		if (n.status === 'pending' || n.status === 'sent' || n.status === 'missed') return shortWhen(n.at);
		return '';
	}

	// Full sentence for screen readers and the hover title.
	function noticeText(n: WhatsAppNotice, i: number): string {
		const base = `Aviso ${i + 1}, ${NOTICE_LABELS[n.kind]}: ${(NOTICE_STATES[n.status] ?? NOTICE_STATES.not_applicable).label}`;
		if (n.status === 'pending' && n.at) return `${base}, programado para ${fmt(n.at)}`;
		if (n.status === 'sent' && n.at) return `${base} el ${fmt(n.at)}`;
		if (n.status === 'failed') return `${base}: el webhook no respondió bien tras varios intentos`;
		if (n.status === 'not_applicable') return `${base}: no se programó (por la hora de la cita o porque no hay webhook para este tipo)`;
		if (n.status === 'cancelled') return `${base}: la reunión se canceló antes de enviarlo`;
		if (n.status === 'missed') return `${base}: no se envió a su hora (el servidor estaba detenido o dormido) y se descartó para no llegar tarde`;
		if (n.status === 'unknown') return `${base}: sin registro (los registros de envío se borran a los 30 días)`;
		return base;
	}

	// ── Fork: "Pasar a otra persona" (owner and admins: any session; a mentor or support
	// person: the ones they attend - the server decides the área, fork_team_supervision.go) ──
	// One Dialog: the candidates of the booking's área (reassign-candidates), what will
	// happen, and one button. No stacked ConfirmDialog (it cannot show busy nor stay open).
	let passOpen = $state(false);
	let passBooking = $state<Booking | null>(null);
	let passCandidates = $state<ReassignCandidate[]>([]);
	let passLoading = $state(false);
	let passLoadError = $state('');
	// «Reintentar» only for a network failure or a 5xx: a 4xx is the server's Spanish refusal
	// (another área, already started...), which trying again cannot change.
	let passLoadRetry = $state(false);
	let passChoice = $state('');
	let passBusy = $state(false);
	let passError = $state('');
	const passChosen = $derived(passCandidates.find((c) => c.id === passChoice));
	// The change reaches the client by WhatsApp only through a webhook of this type: when all
	// four notices are "No aplica" there is none, so the dialog does not promise it.
	const passHasWhatsApp = $derived(!!passBooking?.whatsapp?.some((n) => n.status !== 'not_applicable'));

	async function loadPassCandidates() {
		if (!passBooking) return;
		passLoading = true;
		passLoadError = '';
		passLoadRetry = false;
		try {
			const id = passBooking.id;
			const list = await teamApi.reassignCandidates(id);
			if (passBooking?.id !== id) return;
			passCandidates = list;
		} catch (e: any) {
			// The server explains a refusal in Spanish (e.g. a session of another área).
			const status = typeof e?.status === 'number' ? e.status : 0;
			passLoadRetry = status === 0 || status >= 500;
			passLoadError = e?.message && !passLoadRetry ? reassignErrorText(e) : 'No se pudo cargar la lista de personas.';
		} finally {
			passLoading = false;
		}
	}

	function openPass(b: Booking) {
		passBooking = b;
		passCandidates = [];
		passChoice = '';
		passError = '';
		passOpen = true;
		loadPassCandidates();
	}

	async function confirmPass() {
		if (!passBooking || !passChosen || passBusy) return;
		passBusy = true;
		passError = '';
		try {
			await teamApi.reassign(passBooking.id, passChosen.id);
			// Nobody is told about their own action (fork_host_notices.go teamReassignNotices).
			const toThem = passChosen.id !== $currentUser?.id ? ` y a ${passChosen.name}` : '';
			toast.success(`La reunión ahora la atiende ${passChosen.name}. Se avisó al cliente${toThem}.`);
			passOpen = false;
			await load();
		} catch (e) {
			passError = reassignErrorText(e);
		} finally {
			passBusy = false;
		}
	}

	// Pass only a confirmed session that has not started (the same rule as cancelling): the
	// owner and admins any; everyone else only the ones they attend, of THEIR área (a Mentoría
	// or Soporte session while they are in that área) and already paid - the same checks as
	// the server's teamMemberPassCheck, so a member never gets a button that can only fail.
	function passable(b: Booking) {
		if (!cancellable(b)) return false;
		if (canSeeAll) return true;
		const me = $currentUser;
		return !!me && b.host_id === me.id && !!b.area && b.area === me.area && b.payment_status !== 'pending';
	}
	const passIsMine = $derived(!!passBooking && !!$currentUser && passBooking.host_id === $currentUser.id);

	// Reprogramar: the server lets only the primary host move a session (PATCH .../reschedule
	// 404s for anyone else), and only upcoming ones make sense.
	function reschedulable(b: Booking) {
		return b.status === 'confirmed' && !!$currentUser && b.host_id === $currentUser.id &&
			new Date(b.start_at).getTime() > Date.now();
	}

	// ── Fork: attendance from the video room (list item "attendance") ──
	// A chip in the WhatsApp notices' style, no emoji. Nothing for pending / not applicable.
	const ATTENDANCE_CLS = {
		ok: 'border-green-200 bg-green-50 text-green-800 dark:border-green-900 dark:bg-green-950/40 dark:text-green-300',
		warn: 'border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300',
		bad: 'border-red-200 bg-red-50 text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300',
		live: 'border-sky-200 bg-sky-50 text-sky-800 dark:border-sky-900 dark:bg-sky-950/40 dark:text-sky-300'
	};
	function attendanceChip(b: Booking): { label: string; cls: string } | null {
		const a: Attendance | undefined = b.attendance;
		if (!a) return null;
		switch (a.status) {
			case 'attended':
				return {
					label: a.minutes_together && a.minutes_together > 0 ? `Atendida · ${a.minutes_together} min` : 'Atendida',
					cls: ATTENDANCE_CLS.ok
				};
			case 'attended_unverified':
				return { label: 'Entraron 2 personas; no se identificó a quien atiende', cls: ATTENDANCE_CLS.warn };
			case 'client_absent':
				return { label: 'El cliente no entró', cls: ATTENDANCE_CLS.warn };
			case 'host_absent':
				return { label: `${b.host_name || 'Quien atiende'} no entró`, cls: ATTENDANCE_CLS.bad };
			case 'in_progress':
				return { label: 'En curso', cls: ATTENDANCE_CLS.live };
			case 'nobody':
				return { label: 'Nadie entró', cls: ATTENDANCE_CLS.bad };
			default:
				return null;
		}
	}

	function startReschedule(b: Booking) {
		reschedulingId = b.id;
		reschedulingSlug = b.event_type_slug ?? '';
		rescheduleDate = '';
		slots = [];
		selectedSlot = '';
		rescheduleError = '';
		slotsError = '';
	}

	function cancelReschedule() {
		reschedulingId = null;
	}

	$effect(() => {
		if (rescheduleDate) loadSlots();
	});

	async function loadSlots() {
		if (!rescheduleDate) return;
		slotsLoading = true;
		slotsError = '';
		slots = [];
		selectedSlot = '';
		try {
			// Asked, grouped and drawn in ONE zone, the profile's (displayZone): only the
			// times that start on the picked day there, drawn by fmtSlotTime in that zone.
			const tz = displayZone($prefs);
			const day = rescheduleDate;
			const res = await api.get<{ slots: { start: string; end: string }[] }>(
				`/v1/event-types/${reschedulingSlug}/slots?from=${day}&to=${day}&tz=${encodeURIComponent(tz)}`
			);
			slots = (res.slots ?? []).filter((s) => dayKeyInZone(s.start, $prefs) === day);
		} catch (e: any) {
			slotsError = e.message;
		} finally {
			slotsLoading = false;
		}
	}

	async function confirmReschedule() {
		if (!selectedSlot || !reschedulingId) return;
		rescheduling = true;
		rescheduleError = '';
		try {
			await api.patch(`/v1/bookings/${reschedulingId}/reschedule`, { start_at: selectedSlot });
			reschedulingId = null;
			await load();
		} catch (e: any) {
			rescheduleError = e.message;
		} finally {
			rescheduling = false;
		}
	}

	function fmt(iso: string) { return fmtDateTime(iso, $prefs); }
	function fmtSlotTime(iso: string) { return fmtTime(iso, $prefs); }
	function fmtMoney(cents?: number, cur?: string) {
		if (!cents) return '';
		const amt = (cents / 100).toFixed(2);
		const c = (cur || 'usd').toUpperCase();
		const sym: Record<string, string> = { USD: '$', EUR: '€', GBP: '£', AUD: 'A$', CAD: 'C$', NZD: 'NZ$' };
		return sym[c] ? sym[c] + amt : amt + ' ' + c;
	}
	const payLabel: Record<string, string> = { paid: 'Pagado', refunded: 'Reembolsado', pending: 'Pago pendiente' };
	// Fork: the chips beside the client's name (bookingChips in $lib/booking-card).
	const CHIP_CLS: Record<ChipKind, string> = {
		confirmed: 'bg-green-100 text-green-800 dark:bg-green-950/60 dark:text-green-300',
		cancelled: 'bg-red-100 text-red-700 dark:bg-red-950/60 dark:text-red-300',
		concluded: 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300',
		rescheduled: 'bg-amber-100 text-amber-800 dark:bg-amber-950/60 dark:text-amber-300'
	};
	const HISTORY_FILTERS: HistoryFilter[] = ['', 'concluded', 'cancelled', 'rescheduled'];

	function todayISO() {
		return new Date().toISOString().slice(0, 10);
	}
</script>

<svelte:head><title>Reservas — Calnode</title></svelte:head>

<!-- Stacks on a phone: the scope toggle beside the title overflowed 375 px. -->
<div class="mb-8 flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
	<div>
		<h1 class="text-2xl font-semibold tracking-tight">Reservas</h1>
		<p class="mt-1 text-sm text-muted-foreground">
			{scope === 'all' ? 'Todas las reuniones del equipo de trabajo.' : 'Reuniones de las que eres anfitrión.'}
		</p>
	</div>
	<div class="flex flex-wrap items-center gap-2 sm:shrink-0">
		<Button variant="outline" size="sm" onclick={refresh} disabled={refreshing} aria-label="Actualizar reservas">
			<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class={refreshing ? 'animate-spin' : ''}><path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M3 21v-5h5"/></svg>
			Actualizar
		</Button>
		{#if canSeeAll}
			<div class="inline-flex rounded-md border p-0.5">
				<button
					class="rounded px-3 py-1 text-sm font-medium transition-colors {scope === 'mine' ? 'bg-secondary text-secondary-foreground' : 'text-muted-foreground hover:text-foreground'}"
					onclick={() => setScope('mine')}
				>Mis reservas</button>
				<button
					class="rounded px-3 py-1 text-sm font-medium transition-colors {scope === 'all' ? 'bg-secondary text-secondary-foreground' : 'text-muted-foreground hover:text-foreground'}"
					onclick={() => setScope('all')}
				>Todas las reservas</button>
			</div>
		{/if}
	</div>
</div>

{#if error}<p class="mb-4 rounded-md bg-destructive/10 px-3 py-2 text-sm text-destructive">{error}</p>{/if}

<!-- "No bookings yet" is a claim about the workspace, so it must not be shown when the
     request failed and the counts are simply unknown - that reads as data loss. -->
{#if counts.upcoming === 0 && counts.past === 0 && !hasFilters && !loading && !error}
	<div class="rounded-lg border border-dashed bg-card p-12 text-center">
		<p class="text-sm font-medium">Aún no hay reservas</p>
		<p class="mt-1 text-sm text-muted-foreground">Las reservas aparecerán aquí cuando los asistentes agenden tiempo contigo.</p>
	</div>
{:else}
	<div class="mb-4 flex flex-wrap items-center gap-2">
		<div class="inline-flex rounded-md border p-0.5 text-sm">
			<button type="button" class="rounded px-3 py-1 transition-colors {timeFilter === 'upcoming' ? 'bg-muted font-medium' : 'text-muted-foreground hover:text-foreground'}" onclick={() => setTimeFilter('upcoming')}>Próximas ({counts.upcoming})</button>
			<button type="button" class="rounded px-3 py-1 transition-colors {timeFilter === 'past' ? 'bg-muted font-medium' : 'text-muted-foreground hover:text-foreground'}" onclick={() => setTimeFilter('past')}>Pasadas ({counts.past})</button>
		</div>

		<!-- Fork: on a phone the selects wait behind this button (they took half the screen);
		     from md they sit inline as before. -->
		<Button
			variant="outline"
			size="sm"
			class="ml-auto h-8 md:hidden"
			aria-expanded={filtersOpen}
			aria-controls="booking-filters"
			onclick={() => (filtersOpen = !filtersOpen)}
		>
			<SlidersHorizontalIcon aria-hidden="true" />
			Filtros
			{#if activeFilterCount > 0}
				<span class="ml-0.5 inline-flex min-w-5 items-center justify-center rounded-full bg-primary px-1.5 text-[11px] font-semibold leading-5 text-primary-foreground tabular-nums" aria-hidden="true">{activeFilterCount}</span>
				<span class="sr-only">{activeFilterCount} {activeFilterCount === 1 ? 'filtro activo' : 'filtros activos'}</span>
			{/if}
		</Button>

		<div
			id="booking-filters"
			class="{filtersOpen ? 'grid' : 'hidden'} w-full grid-cols-1 gap-2 md:ml-auto md:flex md:w-auto md:flex-wrap md:items-center"
		>
			<Select.Root type="single" bind:value={fEventType} onValueChange={reload}>
				<Select.Trigger class="h-9 w-full md:w-auto" aria-label="Filtrar por tipo de atención">
					{fEventType ? eventTypeName(fEventType) : 'Todos los tipos de atención'}
				</Select.Trigger>
				<Select.Content>
					<Select.Item value="" label="Todos los tipos de atención">Todos los tipos de atención</Select.Item>
					{#each eventTypes as et (et.slug)}
						<Select.Item value={et.slug} label={et.label}>{et.label}</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>

			{#if canSeeAll && scope === 'all'}
				<!-- Fork: área from the booking's type (Mentoría = the template and every copy). -->
				<Select.Root type="single" bind:value={fArea} onValueChange={reload}>
					<Select.Trigger class="h-9 w-full md:w-auto" aria-label="Filtrar por área">
						{fArea === 'mentoria' || fArea === 'soporte' ? AREA_LABELS[fArea] : 'Todas las áreas'}
					</Select.Trigger>
					<Select.Content>
						<Select.Item value="" label="Todas las áreas">Todas las áreas</Select.Item>
						<Select.Item value="mentoria" label="Mentoría">Mentoría</Select.Item>
						<Select.Item value="soporte" label="Soporte">Soporte</Select.Item>
					</Select.Content>
				</Select.Root>

				<Select.Root type="single" bind:value={fHost} onValueChange={reload}>
					<Select.Trigger class="h-9 w-full md:w-auto" aria-label="Filtrar por anfitrión">
						{members.find((m) => m.id === fHost)?.name ?? 'Todos los anfitriones'}
					</Select.Trigger>
					<Select.Content>
						<Select.Item value="" label="Todos los anfitriones">Todos los anfitriones</Select.Item>
						{#each members as m}
							<Select.Item value={m.id} label={m.name}>{m.name}</Select.Item>
						{/each}
					</Select.Content>
				</Select.Root>

				{#if teams.length > 0}
					<Select.Root type="single" bind:value={fTeam} onValueChange={reload}>
						<Select.Trigger class="h-9 w-full md:w-auto" aria-label="Filtrar por equipo">
							{teams.find((tm) => tm.id === fTeam)?.name ?? 'Todos los equipos'}
						</Select.Trigger>
						<Select.Content>
							<Select.Item value="" label="Todos los equipos">Todos los equipos</Select.Item>
							{#each teams as tm}
								<Select.Item value={tm.id} label={tm.name}>{tm.name}</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				{/if}
			{/if}

			<!-- Fork: only on Pasadas (Próximas holds confirmed sessions only). -->
			{#if timeFilter === 'past'}
				<Select.Root type="single" bind:value={fHistory} onValueChange={reload}>
					<Select.Trigger class="h-9 w-full md:w-auto" aria-label="Filtrar el historial">
						{HISTORY_FILTER_LABELS[fHistory] ?? 'Todas'}
					</Select.Trigger>
					<Select.Content>
						{#each HISTORY_FILTERS as hf (hf)}
							<Select.Item value={hf} label={HISTORY_FILTER_LABELS[hf]}>{HISTORY_FILTER_LABELS[hf]}</Select.Item>
						{/each}
					</Select.Content>
				</Select.Root>
			{/if}

			{#if hasFilters}
				<Button variant="ghost" size="sm" onclick={clearFilters}>Limpiar</Button>
			{/if}
		</div>
	</div>

	{#if loading}
		<p class="py-8 text-sm text-muted-foreground">Cargando…</p>
	{:else if items.length === 0}
		<div class="rounded-lg border border-dashed bg-card p-12 text-center">
			<p class="text-sm text-muted-foreground">
				{hasFilters ? 'No hay reservas que coincidan con estos filtros.' : (timeFilter === 'past' ? 'No hay reservas pasadas.' : 'No hay próximas reservas.')}
			</p>
			{#if hasFilters}
				<Button variant="outline" size="sm" class="mt-3" onclick={clearFilters}>Limpiar filtros</Button>
			{/if}
		</div>
	{:else}
	<!-- Fork (owner, 30 Sep 2026: "se ve muy cargado en el celular"): each booking is a short
	     card - the client, when, the type, a countdown for the person who attends and four
	     tiny WhatsApp dots. Everything else (e-mail, the full notices, answers, attendance,
	     link, actions) is behind "Ver detalles". The order is the server's: upcoming soonest
	     first, past most recent first (query() sends order=asc|desc, applied in SQL so every
	     page keeps it). -->
	<div class="overflow-hidden rounded-xl border bg-card">
		<ul class="divide-y">
			{#each items as b (b.id)}
				{@const open = expandedId === b.id}
				{@const cd = hostCountdown(b)}
				{@const dots = noticeDots(b.whatsapp)}
				{@const isMine = !!$currentUser && b.host_id === $currentUser.id}
				{@const chips = bookingChips(b, now)}
				<li class="transition-colors {open ? 'bg-muted/10' : 'hover:bg-muted/20'}">
					<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
					<!-- The whole card is a tap target for phones; keyboard and screen-reader
					     users get the same toggle as the real "Ver detalles" button below. -->
					<div
						class="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-2.5 px-4 py-3.5 sm:px-5 sm:py-4"
						onclick={(e) => onCardClick(e, b.id)}
					>
						<div class="flex min-w-0 flex-1 basis-[calc(100%-3rem)] items-start gap-3 sm:basis-0">
						<!-- Fork: a generic profile picture, the same on every card - never the
						     client's real photo (owner, 30 Sep 2026). -->
						<Avatar.Root class="mt-0.5 size-10 shrink-0" aria-hidden="true">
							<Avatar.Fallback class="bg-muted text-muted-foreground">
								<UserRoundIcon class="size-5" />
							</Avatar.Fallback>
						</Avatar.Root>
						<div class="min-w-0 flex-1 space-y-0.5">
							<div class="flex flex-wrap items-center gap-x-2 gap-y-1">
								<p class="min-w-0 break-words font-semibold leading-snug {b.status === 'cancelled' ? 'text-muted-foreground' : ''}">
									{b.attendees?.[0]?.name || 'Sin nombre'}
								</p>
								{#each chips as c (c.kind)}
									<Badge
										variant="outline"
										class="h-5 border-transparent px-1.5 text-[11px] {CHIP_CLS[c.kind]}"
										title={c.title}
										aria-label={c.title}
									>{c.label}</Badge>
								{/each}
							</div>
							<p class="text-sm leading-snug text-muted-foreground">
								<span class="font-medium text-foreground/90 tabular-nums">{fmtCardWhen(b.start_at, $prefs, new Date(now))}</span>
								<span class="mx-1" aria-hidden="true">·</span><span class="sr-only">, </span>{b.event_type_name || eventTypeName(b.event_type_slug)}
							</p>
							{#if scope === 'all' && b.host_name}
								<p class="flex items-center gap-1.5 pt-1 text-xs text-muted-foreground">
									<Avatar.Root class="size-5" aria-hidden="true">
										<Avatar.Fallback class="text-[9px] font-semibold">{initials(b.host_name)}</Avatar.Fallback>
									</Avatar.Root>
									<span class="min-w-0 truncate">{isMine ? 'Contigo' : `con ${b.host_name}`}</span>
								</p>
							{/if}
						</div>
						</div>

						{#if cd || dots}
							<div class="order-3 flex w-full items-center gap-3 pl-[52px] sm:order-2 sm:w-auto sm:pl-0">
								{#if cd}
									<span class="inline-flex h-6 items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 text-xs font-medium tabular-nums {COUNTDOWN_CLS[cd.tone]}">
										{#if cd.tone === 'live'}
											<span class="size-1.5 rounded-full bg-green-500 motion-safe:animate-pulse" aria-hidden="true"></span>
										{:else}
											<CalendarClockIcon class="size-3.5 opacity-70" aria-hidden="true" />
										{/if}
										{cd.text}
									</span>
								{/if}
								{#if dots}
									<span class="inline-flex items-center gap-1 {cd ? 'ml-auto sm:ml-0' : ''}" role="img" aria-label={dots.label} title={dots.label}>
										{#each dots.dots as d (d.kind)}
											<span class="size-1.5 rounded-full {DOT_CLS[d.tone]}"></span>
										{/each}
									</span>
								{/if}
							</div>
						{/if}

						<Button
							variant="ghost"
							size="sm"
							class="order-2 h-9 w-9 shrink-0 px-0 text-muted-foreground hover:text-foreground sm:order-3 sm:w-auto sm:px-2.5"
							aria-expanded={open}
							aria-controls="booking-details-{b.id}"
							aria-label={open ? 'Ocultar detalles' : 'Ver detalles'}
							onclick={() => toggleExpand(b.id)}
						>
							<span class="hidden sm:inline">{open ? 'Ocultar' : 'Ver detalles'}</span>
							<ChevronDownIcon class="size-4 transition-transform duration-150 {open ? 'rotate-180' : ''}" aria-hidden="true" />
						</Button>
					</div>

					{#if open}
						<div id="booking-details-{b.id}" class="space-y-5 border-t px-4 pb-4 pt-4 sm:px-5">
							<dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-sm">
								{#if b.attendees?.[0]?.email}
									<dt class="text-muted-foreground">Correo</dt>
									<dd class="break-all">{b.attendees[0].email}</dd>
								{/if}
								<dt class="text-muted-foreground">Fecha</dt>
								<dd class="font-medium">{fmt(b.start_at)}</dd>
								<dt class="text-muted-foreground">Tipo</dt>
								<dd class="break-words">{b.event_type_name || eventTypeName(b.event_type_slug)}</dd>
								<dt class="text-muted-foreground">Atiende</dt>
								<dd class="break-words">{b.host_name || '—'}</dd>
								<dt class="text-muted-foreground">Estado</dt>
								<dd>{chips[0]?.label ?? b.status}</dd>
								{#if b.rescheduled && b.rescheduled.count > 0}
									<dt class="text-muted-foreground">Reprogramación</dt>
									<dd class="break-words">
										{#if b.rescheduled.last_previous_start_at}Reprogramada desde {fmt(b.rescheduled.last_previous_start_at)}{:else}Reprogramada{/if}
										{#if b.rescheduled.count > 1}<span class="text-muted-foreground"> · {b.rescheduled.count} veces</span>{/if}
									</dd>
								{/if}
								{#if attendanceChip(b)}
									{@const chip = attendanceChip(b)!}
									<dt class="text-muted-foreground">Asistencia</dt>
									<dd class="min-w-0">
										<span class="inline-flex max-w-full rounded-md border px-2 py-0.5 text-xs font-medium {chip.cls}">{chip.label}</span>
									</dd>
								{/if}
								{#if b.status === 'cancelled' && b.cancellation_reason}
									<dt class="text-muted-foreground">Motivo</dt>
									<dd class="break-words text-muted-foreground">{b.cancellation_reason}</dd>
								{/if}
								{#if b.payment_status}
									<dt class="text-muted-foreground">Pago</dt>
									<dd>
										{#if b.payment_status === 'paid'}
											<Badge class="border-emerald-200 bg-emerald-50 text-emerald-700">{fmtMoney(b.amount_paid_cents, b.amount_paid_currency) || payLabel.paid}</Badge>
										{:else if b.payment_status === 'refunded'}
											<Badge variant="secondary" class="text-muted-foreground">reembolsado{#if b.amount_paid_cents} · {fmtMoney(b.amount_paid_cents, b.amount_paid_currency)}{/if}</Badge>
										{:else if b.payment_status === 'pending'}
											<Badge class="border-amber-200 bg-amber-50 text-amber-700">no pagado{#if b.amount_paid_cents} · {fmtMoney(b.amount_paid_cents, b.amount_paid_currency)}{/if}</Badge>
										{:else}
											{payLabel[b.payment_status] ?? b.payment_status}
										{/if}
									</dd>
								{/if}
								{#if b.location_value}
									<dt class="text-muted-foreground">Ubicación</dt>
									<dd class="break-all">
										{#if /^https?:/.test(b.location_value)}
											<a href={b.location_value} target="_blank" rel="noopener noreferrer" class="text-primary underline">{b.location_value}</a>
										{:else}{b.location_value}{/if}
									</dd>
								{/if}
								<dt class="text-muted-foreground">Reservado el</dt>
								<dd class="text-muted-foreground">{fmt(b.created_at)}</dd>
							</dl>

							{#if b.whatsapp && b.whatsapp.length > 0}
								<!-- Full width, and four columns only once the details themselves are
								     wide (@container): the viewport says nothing about the room left
								     beside the desktop sidebar, which squeezed four columns to "C…". -->
								<div class="@container">
									<p class="mb-1.5 text-xs font-semibold uppercase tracking-wider text-muted-foreground">Avisos de WhatsApp</p>
									<ul class="grid grid-cols-2 gap-1.5 @2xl:grid-cols-4" aria-label="Avisos de WhatsApp">
										{#each b.whatsapp as n, i (n.kind)}
											{@const st = NOTICE_STATES[n.status] ?? NOTICE_STATES.not_applicable}
											{@const detail = noticeDetail(n)}
											<li
												class="flex min-w-0 items-center gap-1.5 rounded-md border px-2 py-1 text-xs {st.cls}"
												title={noticeText(n, i)}
												aria-label={noticeText(n, i)}
											>
												<span class="flex size-5 shrink-0 items-center justify-center rounded-full bg-background/80 text-[11px] font-semibold text-foreground no-underline" aria-hidden="true">{i + 1}</span>
												<span class="min-w-0 leading-tight" aria-hidden="true">
													<span class="block truncate font-medium">{NOTICE_LABELS[n.kind] ?? n.kind}</span>
													<span class="block truncate">{st.label}</span>
													{#if detail}<span class="block truncate tabular-nums">{detail}</span>{/if}
												</span>
											</li>
										{/each}
									</ul>
								</div>
							{/if}

							<div>
								<p class="mb-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">Respuestas del formulario</p>
								{#if answersLoading[b.id]}
									<p class="text-sm text-muted-foreground">Cargando…</p>
								{:else if answersFailed[b.id]}
									<div class="flex flex-col gap-2 rounded-md bg-destructive/10 px-3 py-2 sm:flex-row sm:items-center sm:justify-between" role="alert">
										<p class="text-sm text-destructive">No se pudieron cargar las respuestas.</p>
										<Button variant="outline" size="sm" onclick={() => loadAnswers(b.id)}>Reintentar</Button>
									</div>
								{:else if !answersCache[b.id] || answersCache[b.id].length === 0}
									<p class="text-sm text-muted-foreground">No hay respuestas de formulario para esta reserva.</p>
								{:else}
									<dl class="space-y-2">
										{#each answersCache[b.id] as a}
											<div class="flex flex-col gap-0.5 text-sm sm:flex-row sm:gap-4">
												<dt class="shrink-0 font-medium text-foreground sm:w-48">{a.label}</dt>
												<dd class="break-words text-muted-foreground {a.type !== 'checkbox' ? 'whitespace-pre-wrap' : ''}">
													{#if a.type === 'checkbox'}
														<!-- Liberal comparison on purpose. Checkbox answers are canonicalised to
														     "yes"/"no" on the way in now, but rows created before that landed hold
														     whatever the surface sent - the embed widget sent "Yes". A strict
														     === 'yes' renders those as "No", i.e. the opposite of what the guest
														     ticked, which matters when the question is a consent checkbox. -->
														{['yes', 'true', '1', 'on', 'checked'].includes(String(a.value).trim().toLowerCase()) ? 'Sí' : 'No'}
													{:else}
														{a.value || '—'}
													{/if}
												</dd>
											</div>
										{/each}
									</dl>
								{/if}
							</div>

							<!-- The actions, with their existing rules: only the person who attends
							     moves their own upcoming session; pass and cancel only a confirmed one
							     that has not started. -->
							{#if b.status === 'confirmed' && (reschedulingId === b.id || reschedulable(b) || passable(b) || canCancel(b))}
								<div class="flex flex-wrap gap-2 border-t pt-4">
									{#if reschedulingId === b.id}
										<Button variant="outline" size="sm" onclick={cancelReschedule}>
											Cancelar reprogramación
										</Button>
									{:else}
										{#if reschedulable(b)}
											<Button variant="outline" size="sm" onclick={() => startReschedule(b)}>
												<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="18" rx="2" ry="2"/><line x1="16" y1="2" x2="16" y2="6"/><line x1="8" y1="2" x2="8" y2="6"/><line x1="3" y1="10" x2="21" y2="10"/></svg>
												Reprogramar
											</Button>
										{/if}
										{#if passable(b)}
											<Button variant="outline" size="sm" onclick={() => openPass(b)}>
												Pasar a otra persona
											</Button>
										{/if}
										{#if canCancel(b)}
											<Button
												variant="outline"
												size="sm"
												class="text-destructive hover:bg-destructive/10 hover:text-destructive"
												onclick={() => requestCancel(b)}
											>
												Cancelar reunión
											</Button>
										{/if}
									{/if}
								</div>
							{/if}
						</div>
					{/if}

					{#if reschedulingId === b.id}
						<div class="border-t bg-muted/30 px-4 py-4 sm:px-5">
							<p class="mb-3 text-sm font-medium">Reprogramar — {b.attendees?.[0]?.name ?? 'asistente'}</p>

							<div class="flex flex-wrap items-end gap-3">
								<div class="space-y-1.5">
									<p class="text-sm font-medium">Nueva fecha</p>
									<DatePicker
										bind:value={rescheduleDate}
										placeholder="Elige una fecha"
										minToday
										class="w-[180px]"
									/>
								</div>

								{#if slotsLoading}
									<p class="pb-1 text-sm text-muted-foreground">Cargando horarios…</p>
								{:else if slotsError}
									<p class="rounded-md bg-destructive/10 px-3 py-1.5 text-sm text-destructive">{slotsError}</p>
								{:else if rescheduleDate && slots.length === 0}
									<p class="pb-1 text-sm text-muted-foreground">No hay horarios disponibles en esta fecha.</p>
								{/if}
							</div>

							{#if slots.length > 0}
								<div class="mt-3 flex flex-wrap gap-2">
									{#each slots as slot}
										<button
											onclick={() => (selectedSlot = slot.start)}
											class="inline-flex items-center justify-center rounded-md px-3 py-1.5 text-xs font-medium transition-colors {selectedSlot === slot.start ? 'bg-primary text-primary-foreground hover:bg-primary/90' : 'border bg-background hover:bg-accent hover:text-accent-foreground'}"
										>
											{fmtSlotTime(slot.start)}
										</button>
									{/each}
								</div>
							{/if}

							{#if rescheduleError}
								<p class="mt-3 rounded-md bg-destructive/10 px-3 py-2 text-sm text-destructive">{rescheduleError}</p>
							{/if}

							{#if selectedSlot}
								<div class="mt-4 flex flex-wrap gap-2">
									<Button onclick={confirmReschedule} disabled={rescheduling}>
										{rescheduling ? 'Reprogramando…' : `Confirmar — ${fmtSlotTime(selectedSlot)}`}
									</Button>
									<Button variant="outline" onclick={cancelReschedule}>
										Cancelar
									</Button>
								</div>
							{/if}
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	</div>
	{#if total > PAGE_SIZE}
		<div class="mt-4 flex items-center justify-between gap-4">
			<p class="text-sm text-muted-foreground">Mostrando {pageStart}–{pageEnd} de {total}</p>
			<div class="flex items-center gap-2">
				<Button variant="outline" size="sm" disabled={offset === 0} onclick={() => goTo(offset - PAGE_SIZE)}>
					Anterior
				</Button>
				<Button variant="outline" size="sm" disabled={pageEnd >= total} onclick={() => goTo(offset + PAGE_SIZE)}>
					Siguiente
				</Button>
			</div>
		</div>
	{/if}
	{/if}
{/if}

<!-- Fork: "Pasar a otra persona" - one Dialog, sized for a phone (no edge-to-edge at 375 px). -->
<Dialog.Root bind:open={passOpen}>
	<Dialog.Content class="max-w-[calc(100%-2rem)] rounded-lg sm:max-w-md">
		<Dialog.Header>
			<Dialog.Title>Pasar a otra persona</Dialog.Title>
			<Dialog.Description>
				{#if passBooking}
					{passBooking.attendees?.[0]?.name || 'Sin nombre'} · {fmt(passBooking.start_at)}
					{#if passBooking.host_name} · la atiende {passBooking.host_name}{/if}
				{/if}
			</Dialog.Description>
		</Dialog.Header>

		<div class="max-h-[50vh] space-y-3 overflow-y-auto">
			{#if passLoading}
				<p class="text-sm text-muted-foreground">Cargando personas…</p>
			{:else if passLoadError}
				<div class="flex flex-col gap-2 rounded-md bg-destructive/10 px-3 py-2 sm:flex-row sm:items-center sm:justify-between" role="alert">
					<p class="text-sm text-destructive">{passLoadError}</p>
					{#if passLoadRetry}
						<Button variant="outline" size="sm" onclick={loadPassCandidates}>Reintentar</Button>
					{/if}
				</div>
			{:else if passCandidates.length === 0}
				<p class="text-sm text-muted-foreground">No hay otra persona del área disponible. Puedes cancelar la reunión en su lugar.</p>
			{:else}
				<div class="space-y-1.5">
					<Label for="pass-to">¿A quién?</Label>
					<Select.Root type="single" bind:value={passChoice} disabled={passBusy}>
						<Select.Trigger id="pass-to" class="w-full">
							{passChosen?.name ?? 'Elige una persona…'}
						</Select.Trigger>
						<Select.Content>
							{#each passCandidates as c (c.id)}
								<Select.Item value={c.id} label={c.name}>
									{c.name}{#if c.area === 'mentoria' || c.area === 'soporte'}<span class="ml-1 text-xs text-muted-foreground">· {AREA_LABELS[c.area]}</span>{/if}
								</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				</div>
				<p class="text-sm text-muted-foreground">
					La fecha y la hora no cambian y la reunión pasa a la agenda de esa persona.
					{#if passHasWhatsApp}
						Se avisará al cliente por WhatsApp y por correo de que ahora lo atiende la persona que elijas.
						{#if canSeeAll}
							<span class="block pt-1 text-xs">El WhatsApp al cliente sale si el webhook de «Cita reprogramada» incluye el mensaje.</span>
						{/if}
					{:else}
						Se avisará al cliente por correo, si está configurado.
					{/if}
					{#if passIsMine}
						La persona que elijas recibirá un aviso por WhatsApp (si tiene su número) de que le pasaste la sesión.
					{:else}
						Se avisa por WhatsApp a quien la recibe y a quien la atendía (si tienen su número), nunca a ti por un cambio que haces tú.
					{/if}
				</p>
			{/if}
			{#if passError}
				<p class="rounded-md bg-destructive/10 px-3 py-2 text-sm text-destructive" role="alert">{passError}</p>
			{/if}
		</div>

		<Dialog.Footer class="gap-2">
			<Button variant="outline" disabled={passBusy} onclick={() => (passOpen = false)}>Cancelar</Button>
			<Button disabled={!passChosen || passBusy} onclick={confirmPass}>
				{passBusy ? 'Pasando…' : passChosen ? `Pasar a ${passChosen.name}` : 'Pasar'}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

<ConfirmDialog
	bind:open={confirmOpen}
	title={pendingCancelName ? `¿Cancelar la reunión con ${pendingCancelName}?` : '¿Cancelar esta reunión?'}
	description={pendingCancelMine
		? 'Se avisará al cliente con el motivo y el horario quedará libre. Los recordatorios de WhatsApp pendientes se detienen. Esta acción no se puede deshacer.'
		: 'Se avisará al cliente y también a quien atiende la sesión, si tiene WhatsApp, y el horario quedará libre. Los recordatorios de WhatsApp pendientes se detienen. Esta acción no se puede deshacer.'}
	confirmText="Cancelar reunión"
	cancelText="Mantener reunión"
	destructive
	confirmDisabled={!cancelReasonOk}
	onConfirm={cancel}
>
	<div class="space-y-1.5">
		<Label for="cancel-reason">Motivo <span class="font-normal text-muted-foreground">({pendingCancelMine ? 'obligatorio: el cliente lo verá en el aviso de WhatsApp y en el correo' : 'obligatorio: el cliente y quien atiende lo verán en el aviso de WhatsApp y en el correo'})</span></Label>
		<Textarea
			id="cancel-reason"
			bind:value={cancelReason}
			rows={3}
			maxlength={300}
			required
			aria-required="true"
			aria-describedby={cancelReasonOk ? undefined : 'cancel-reason-hint'}
			placeholder="Por ejemplo: el mentor tuvo un imprevisto"
			class="text-base sm:text-sm"
		/>
		{#if !cancelReasonOk}
			<p id="cancel-reason-hint" class="text-xs text-muted-foreground">Escribe el motivo (al menos 3 letras).</p>
		{/if}
	</div>
</ConfirmDialog>
