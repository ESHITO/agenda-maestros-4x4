<script lang="ts">
	import { onMount } from 'svelte';
	import { onResume } from '$lib/refresh';
	import { base } from '$app/paths';
	import {
		api,
		teamApi,
		copyText,
		reassignErrorText,
		isTeamCopy,
		AREA_LABELS,
		INVITE_ROLE_LABELS,
		type Area,
		type CopyLink,
		type EventType,
		type Invite,
		type InviteRole,
		type ReassignCandidate,
		type TeamMember,
		type TeamSettings,
		type TeamTransitions,
		type UpcomingBooking,
		type User
	} from '$lib/api';
	import { currentUser } from '$lib/stores';
	// Fork: each Soporte person's time between sessions (fork_member_transition.go).
	import { TRANSITION_CHOICES, effectiveInterval, supportCadenceSentence } from '$lib/transition';
	import { prefs, displayZone } from '$lib/prefs';
	import { Button } from '$lib/components/ui/button';
	import { ConfirmDialog } from '$lib/components/ui/confirm-dialog';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Textarea } from '$lib/components/ui/textarea';
	import { Badge } from '$lib/components/ui/badge';
	import * as Select from '$lib/components/ui/select';
	import * as Avatar from '$lib/components/ui/avatar';
	import AvatarCropDialog from '$lib/components/AvatarCropDialog.svelte';
	// Fork: each person's WhatsApp for the host notices (fork_member_whatsapp.go).
	import WhatsAppNumberField from '$lib/components/WhatsAppNumberField.svelte';
	import { memberWhatsAppApi } from '$lib/whatsapp-phone';
	import { toast } from 'svelte-sonner';

	let members: TeamMember[] = $state([]);
	let invites: Invite[] = $state([]);
	let loading = $state(true);
	let error = $state('');
	let showArchived = $state(false);

	// Invite form. The role is stored with the invite and applied when it is claimed
	// (Administrador only for the owner; the server enforces it too).
	let showInvite = $state(false);
	let inviteEmail = $state('');
	let inviteRole = $state<InviteRole>('mentoria');
	let inviting = $state(false);
	let inviteError = $state('');
	let inviteResult = $state<{ invite_url: string; email: string; email_sent: boolean; note: string } | null>(null);
	let copied = $state(false);

	// Confirm dialog
	let confirmOpen = $state(false);
	let confirmTitle = $state('');
	let confirmDescription = $state('');
	let confirmActionText = $state('Confirmar');
	let confirmDestructive = $state(true);
	let pendingAction: (() => void) | null = null;

	function openConfirm(opts: { title: string; description: string; confirmText: string; action: () => void; destructive?: boolean }) {
		confirmTitle = opts.title;
		confirmDescription = opts.description;
		confirmActionText = opts.confirmText;
		confirmDestructive = opts.destructive ?? true;
		pendingAction = opts.action;
		confirmOpen = true;
	}

	// Password reset — keyed by user id
	let resetTarget = $state<string | null>(null);
	let resetPassword = $state('');
	let resetting = $state(false);
	let resetError = $state('');
	let resetOk = $state(false);

	// Resolve-meetings (archive) dialog. Each booking offers only the people of its área
	// (GET /v1/bookings/{id}/reassign-candidates): a Mentoría session can go to another
	// mentor, a Soporte one to the support staff.
	let resolveOpen = $state(false);
	let resolveMember = $state<TeamMember | null>(null);
	let resolveBookings = $state<UpcomingBooking[]>([]);
	let resolveChoice = $state<Record<string, string>>({});
	let resolveCandidates = $state<Record<string, ReassignCandidate[] | 'loading' | 'error'>>({});
	// Sent as typed: it reaches the client in the e-mail and the WhatsApp {motivo}. Required to
	// cancel (owner, 31 Oct 2026: the client is always told why), at least 3 letters - the same
	// rule as Reservas' «Cancelar reunión» and the manage page.
	let resolveReason = $state('');
	const resolveReasonOk = $derived(resolveReason.trim().length >= 3);
	let resolveBusy = $state(false);
	let resolveError = $state('');

	// Fork: predefined types (owner edits, admins read).
	let settings = $state<TeamSettings | null>(null);
	let settingsError = $state('');
	let ownerTypes = $state<EventType[]>([]);
	let tplChoice = $state('');
	let supChoice = $state('');
	let savingSettings = $state(false);
	let settingsWarnings = $state<string[]>([]);

	const me = $derived($currentUser);
	const isOwnerViewer = $derived(!!$currentUser?.is_owner);

	// Members and invites at once. Only the newest call applies (a quick archive toggle, or
	// a background refresh crossing a save, must not paint an older list over a newer one).
	let loadSeq = 0;
	async function load() {
		const seq = ++loadSeq;
		const [m, inv] = await Promise.allSettled([
			api.get<TeamMember[]>(showArchived ? '/v1/users?include_archived=true' : '/v1/users'),
			api.get<Invite[]>('/v1/invites')
		]);
		if (seq !== loadSeq) return;
		if (m.status === 'fulfilled') {
			members = m.value;
			error = '';
		} else {
			error = m.reason?.message || 'Error de conexión';
		}
		// Its own failure costs only the invites section.
		invites = inv.status === 'fulfilled' ? inv.value : [];
		loading = false;
		if (m.status === 'fulfilled' && !Object.keys(noticeCopies).length) void loadNoticeCopies();
	}

	async function loadSettings() {
		try {
			applySettings(await teamApi.getSettings());
			settingsError = '';
		} catch (e: any) {
			settingsError = e?.message || 'Error de conexión';
		}
	}

	function applySettings(s: TeamSettings) {
		settings = s;
		tplChoice = s.mentoria_template?.id ?? '';
		supChoice = s.soporte_template?.id ?? '';
	}

	// The template of each área (Mentoría → T, Soporte → S); null = not set.
	function templateOf(a: Area) {
		if (a === 'mentoria') return settings?.mentoria_template ?? null;
		if (a === 'soporte') return settings?.soporte_template ?? null;
		return null;
	}

	// The owner picks among their own types: never a copy, never archived, and only ones in
	// the built-in video room (the server refuses the rest with a Spanish 400).
	async function loadOwnerTypes() {
		if (!$currentUser?.is_owner) return;
		try {
			const res = await api.get<{ items: EventType[] }>('/v1/event-types');
			ownerTypes = (res.items ?? []).filter(
				(et) => et.owned !== false && !isTeamCopy(et.team?.kind) && !et.archived && et.location_type === 'livekit'
			);
		} catch {
			ownerTypes = [];
		}
	}

	// --- Fork: time between sessions (Soporte cards; owner and admins edit it) ---
	// Mentoría follows its template (edited in the event type); each Soporte person may have
	// their own, which the owner or an admin can also set here (same rule as the role: an
	// admin only for non-admin members).
	let transitions = $state<TeamTransitions | null>(null);
	let transitionBusy = $state<Record<string, boolean>>({});
	const TEMPLATE_CHOICE = 'template';

	async function loadTransitions() {
		if (!$currentUser?.is_admin) return;
		try {
			transitions = await teamApi.teamTransitions();
		} catch {
			transitions = null; // only the small selects disappear
		}
	}
	function canEditTransition(m: TeamMember): boolean {
		if (!me || !transitions?.has_template || m.archived || m.area !== 'soporte' || !m.personal_link?.active) return false;
		if (me.is_owner || m.id === me.id) return true;
		return me.is_admin && !m.is_admin && !m.is_owner;
	}
	function transitionChoice(m: TeamMember): string {
		const v = transitions?.items[m.id];
		return v === undefined ? TEMPLATE_CHOICE : String(v);
	}
	function transitionLabel(v: string): string {
		if (v === TEMPLATE_CHOICE) return `Como la plantilla (${transitions?.template_minutes ?? 0} min)`;
		return Number(v) === 0 ? 'Sin transición (0 min)' : `${v} min`;
	}
	function transitionCadence(m: TeamMember): string {
		if (!transitions) return '';
		const v = transitions.items[m.id];
		const interval = effectiveInterval(transitions.duration, transitions.template_interval, v === undefined ? null : v);
		return supportCadenceSentence(
			transitions.duration,
			interval,
			m.id === me?.id ? 'Tus' : 'Sus',
			v === undefined ? transitions.template_minutes : v
		);
	}
	async function changeTransition(m: TeamMember, v: string | undefined) {
		if (!transitions || !v || v === transitionChoice(m) || transitionBusy[m.id]) return;
		const minutes = v === TEMPLATE_CHOICE ? null : Number(v);
		const prev = transitions.items;
		const next = { ...prev };
		if (minutes === null) delete next[m.id];
		else next[m.id] = minutes;
		transitions = { ...transitions, items: next }; // optimistic
		transitionBusy = { ...transitionBusy, [m.id]: true };
		try {
			await teamApi.putUserTransition(m.id, minutes);
			toast.success(
				minutes === null
					? `${m.name} usará el tiempo de la plantilla entre sesiones.`
					: `${m.name}: ${minutes} min entre sesiones.`
			);
		} catch (e: any) {
			if (transitions) transitions = { ...transitions, items: prev };
			toast.error(e?.message || 'No se pudo guardar el tiempo entre sesiones.');
		} finally {
			transitionBusy = { ...transitionBusy, [m.id]: false };
		}
	}

	onMount(() => {
		load();
		loadSettings();
		loadOwnerTypes();
		loadTransitions();
		// The copy lists need the members first: loaded once the team is in (see load()).
		// Owner report (30 Sep 2026): changes only showed after a reload. Coming back to the
		// tab re-reads the team in place; the predefined-type settings only when the owner is
		// not in the middle of changing them.
		return onResume(
			() =>
				Promise.all([
					load(),
					Object.values(transitionBusy).some(Boolean) ? null : loadTransitions(),
					settingsDirty || savingSettings ? null : loadSettings(),
					settingsDirty || savingSettings ? null : loadOwnerTypes()
				]),
			{ minIntervalMs: 5_000 }
		);
	});

	async function toggleArchived() {
		showArchived = !showArchived;
		await load();
	}

	async function sendInvite() {
		inviteError = '';
		inviteResult = null;
		if (!inviteEmail.trim()) { inviteError = 'El correo electrónico es obligatorio.'; return; }
		inviting = true;
		try {
			const res = await teamApi.createInvite(inviteEmail.trim().toLowerCase(), inviteRole);
			inviteResult = res;
			inviteEmail = '';
			inviteRole = 'mentoria';
			await load();
		} catch (e: any) {
			inviteError = e.message;
		} finally {
			inviting = false;
		}
	}

	function revokeInvite(id: string) {
		openConfirm({
			title: '¿Revocar invitación?',
			description: 'El enlace dejará de funcionar de inmediato.',
			confirmText: 'Revocar',
			action: async () => {
				try { await api.del(`/v1/invites/${id}`); await load(); }
				catch (e: any) { error = e.message; }
			}
		});
	}

	// Re-issue a pending invite: mints a fresh link + new 7-day expiry and re-emails
	// it (the old link stops working). The original token can't be recovered.
	async function resendInvite(id: string) {
		try {
			const res = await api.post<{ email: string; invite_url: string; email_sent: boolean }>(
				`/v1/invites/${id}/resend`, {}
			);
			await load();
			if (res.email_sent) {
				toast.success(`Invitación reenviada a ${res.email}`);
			} else {
				// No SMTP configured — surface the fresh link so the admin can send it manually.
				showInvite = true;
				inviteResult = {
					invite_url: res.invite_url, email: res.email, email_sent: false,
					note: 'El correo no está configurado — copia este enlace y envíalo manualmente.'
				};
				toast.success(`Nuevo enlace generado para ${res.email}`);
			}
		} catch (e: any) {
			toast.error(e.message || 'No se pudo reenviar la invitación');
		}
	}

	// --- Role and área (PUT /v1/users/{id}/team-role, one call) ---
	// UI role: Mentor / Soporte / Sin área are members with that área; Administrador keeps
	// its área as "También atiende". Matrix (the server enforces the same):
	//   owner  → any non-owner (tier + área), and their own área ("También atiende");
	//   admin  → only the área of non-admin members (never another admin, never themselves);
	//   nobody else changes anything.
	type UiRole = 'mentoria' | 'soporte' | 'none' | 'admin';
	const UI_ROLE_LABELS: Record<UiRole, string> = {
		mentoria: 'Mentor',
		soporte: 'Soporte',
		none: 'Sin área (no atiende)',
		admin: 'Administrador'
	};
	function uiRole(m: TeamMember): UiRole {
		if (m.is_admin) return 'admin';
		return m.area === 'mentoria' || m.area === 'soporte' ? m.area : 'none';
	}
	function areaOf(m: TeamMember): Area {
		return m.area === 'mentoria' || m.area === 'soporte' ? m.area : '';
	}

	function canEditRole(m: TeamMember): boolean {
		if (!me || m.archived || m.is_owner || m.id === me.id) return false;
		if (me.is_owner) return true;
		return me.is_admin && !m.is_admin;
	}
	// Only the owner sets "También atiende": on admins, and on their own row.
	function canEditAlso(m: TeamMember): boolean {
		if (!me?.is_owner || m.archived) return false;
		return (m.is_admin && !m.is_owner) || (m.is_owner && m.id === me.id);
	}
	// The templates' owner gets no copy of either (each template IS their link), so on their
	// own row an área whose template is set is not offered (the server refuses it with a 400).
	function alsoOptions(m: TeamMember): Area[] {
		const all: Area[] = ['mentoria', 'soporte'];
		if (!m.is_owner) return ['', ...all];
		const out: Area[] = ['', ...(settings ? all.filter((a) => !templateOf(a)) : [])];
		// An área stored before its template was set stays listed, so it can be cleared.
		const cur = areaOf(m);
		if (cur && !out.includes(cur)) out.push(cur);
		return out;
	}
	// Nothing left to choose → the select is not shown.
	function showAlso(m: TeamMember): boolean {
		return canEditAlso(m) && alsoOptions(m).length > 1;
	}
	// The owner's own row: the templates they own are their links.
	function ownerLinks(m: TeamMember): { name: string; slug: string }[] {
		if (!m.is_owner || m.archived || m.id !== me?.id || !settings) return [];
		return [settings.mentoria_template, settings.soporte_template]
			.filter((t) => !!t)
			.map((t) => ({ name: t.name, slug: t.slug }));
	}
	const alsoLabel = (a: Area) => (a ? AREA_LABELS[a] : 'No atiende');

	function roleOptionsFor(): UiRole[] {
		return me?.is_owner ? ['mentoria', 'soporte', 'none', 'admin'] : ['mentoria', 'soporte', 'none'];
	}

	function changeRole(m: TeamMember, v: string | undefined) {
		if (!v || v === uiRole(m)) return;
		const r = v as UiRole;
		if (r === 'admin') applyTeamRole(m, { tier: 'admin', area: areaOf(m) });
		else applyTeamRole(m, { tier: 'member', area: r === 'none' ? '' : r });
	}
	function changeAlso(m: TeamMember, v: string | undefined) {
		const a = (v === 'mentoria' || v === 'soporte' ? v : '') as Area;
		if (a === areaOf(m)) return;
		// The owner's tier stays owner; 'admin' is what the owner already is (is_admin = 1).
		applyTeamRole(m, { tier: 'admin', area: a });
	}

	// Slugs whose bookings belong to the person's current área: their copy (their personal
	// link) and that área's template. Empty = cannot tell. The owner has no copy: their
	// personal_link is T itself, whatever área they leave, so only the template counts
	// (the same family the server's upcoming_in_previous_area counts).
	function areaSlugs(m: TeamMember, a: Area): Set<string> {
		const out = new Set<string>();
		if (!a) return out;
		if (!m.is_owner && m.personal_link?.slug) out.add(m.personal_link.slug);
		const t = templateOf(a);
		if (t?.slug) out.add(t.slug);
		return out;
	}

	// Before an área change that leaves upcoming sessions behind, say so (they stay with the
	// person until someone passes them on or cancels them).
	async function applyTeamRole(m: TeamMember, body: { tier: 'admin' | 'member'; area: Area }) {
		const prev = areaOf(m);
		const slugs = areaSlugs(m, prev);
		// The owner leaving an área with no template: nothing of it can be told apart from
		// their Mentoría sessions, so no warning (the change itself still reports the count).
		if (prev && body.area !== prev && !(m.is_owner && slugs.size === 0)) {
			try {
				const res = await teamApi.upcomingBookings(m.id);
				const left = (res.items ?? []).filter((b) => slugs.size === 0 || slugs.has(b.event_type_slug));
				if (left.length > 0) {
					const n = left.length;
					const what = slugs.size === 0 ? (n === 1 ? 'sesión próxima' : 'sesiones próximas') : `${n === 1 ? 'sesión próxima' : 'sesiones próximas'} de ${AREA_LABELS[prev]}`;
					openConfirm({
						title: `${m.name} tiene ${n} ${what}`,
						description: m.is_owner
							? 'Seguirán a tu nombre hasta que las pases a otra persona o las canceles desde Reservas. Tus enlaces (las plantillas) siguen aceptando reservas.'
							: 'Seguirán a su nombre hasta que las pases a otra persona o las canceles desde Reservas. Su enlace personal dejará de aceptar reservas nuevas.',
						confirmText: 'Cambiar de todas formas',
						destructive: false,
						action: () => doTeamRole(m, body)
					});
					return;
				}
			} catch { /* the pre-check is a courtesy: the change itself still reports the count */ }
		}
		await doTeamRole(m, body);
	}

	async function doTeamRole(m: TeamMember, body: { tier: 'admin' | 'member'; area: Area }) {
		try {
			const res = await teamApi.putTeamRole(m.id, body);
			const label = m.is_owner
				? (body.area ? `también atiende ${AREA_LABELS[body.area]}` : 'no atiende ningún área')
				: body.tier === 'admin'
					? `ahora es administrador${body.area ? ` y atiende ${AREA_LABELS[body.area]}` : ''}`
					: body.area === ''
						? (m.is_admin ? 'deja de ser administrador y no atiende Mentoría ni Soporte' : 'ya no atiende Mentoría ni Soporte')
						: `ahora es ${UI_ROLE_LABELS[body.area].toLowerCase()}`;
			// A person without weekly hours gets a personal link that shows no times: say so,
			// or the owner expects them to get bookings. Only while that área's template is set.
			const noHours = !m.is_owner && !!templateOf(body.area) && res?.has_availability === false;
			toast.success(`${m.name} ${label}${noHours ? '. Su enlace no mostrará horarios hasta que ponga su disponibilidad.' : ''}`);
			if (res?.upcoming_in_previous_area && res.upcoming_in_previous_area > 0) {
				const n = res.upcoming_in_previous_area;
				toast.warning(`${m.name} tiene ${n} ${n === 1 ? 'sesión próxima' : 'sesiones próximas'} del área anterior: pásalas a otra persona desde Reservas.`);
			}
			await Promise.all([load(), loadSettings()]);
		} catch (e: any) {
			toast.error(e.message || 'No se pudo cambiar el rol');
			await load();
		}
	}

	function confirmTransfer(m: TeamMember) {
		openConfirm({
			title: `¿Transferir la propiedad a ${m.name}?`,
			description: 'Pasarás a ser administrador y esta persona será la propietaria del espacio de trabajo. Solo el propietario puede hacer esto.',
			confirmText: 'Transferir propiedad',
			action: async () => {
				try { await api.post(`/v1/users/${m.id}/transfer-ownership`); toast.success(`${m.name} ahora es el propietario`); await load(); }
				catch (e: any) { toast.error(e.message || 'No se pudo transferir la propiedad'); }
			}
		});
	}

	// --- Archive / restore ---
	async function startArchive(m: TeamMember) {
		error = '';
		try {
			const res = await teamApi.upcomingBookings(m.id);
			if (res.items.length > 0) {
				resolveMember = m;
				resolveBookings = res.items;
				resolveChoice = {};
				resolveCandidates = {};
				resolveReason = '';
				resolveError = '';
				resolveOpen = true;
				loadCandidates(res.items);
			} else {
				openConfirm({
					title: `¿Archivar a ${m.name}?`,
					description: 'Perderá el acceso de inmediato y sus tipos de atención se desactivarán. Su registro e historial se conservan — podrás restaurarlo más adelante.',
					confirmText: 'Archivar',
					action: () => doArchive(m.id)
				});
			}
		} catch (e: any) { error = e.message; }
	}

	// One request at a time: the list is short and the server has a single DB connection.
	async function loadCandidates(list: UpcomingBooking[]) {
		for (const b of list) {
			resolveCandidates = { ...resolveCandidates, [b.id]: 'loading' };
			try {
				const cands = (await teamApi.reassignCandidates(b.id)).filter((c) => c.id !== resolveMember?.id);
				resolveCandidates = { ...resolveCandidates, [b.id]: cands };
			} catch {
				resolveCandidates = { ...resolveCandidates, [b.id]: 'error' };
			}
		}
	}
	function candidatesOf(id: string): ReassignCandidate[] {
		const c = resolveCandidates[id];
		return Array.isArray(c) ? c : [];
	}

	async function doArchive(id: string) {
		try { await api.post(`/v1/users/${id}/archive`); toast.success('Miembro archivado'); await Promise.all([load(), loadSettings()]); }
		catch (e: any) { toast.error(e.message || 'No se pudo archivar al miembro'); }
	}

	async function restoreMember(m: TeamMember) {
		try { await api.post(`/v1/users/${m.id}/restore`); toast.success(`${m.name} restaurado`); await Promise.all([load(), loadSettings()]); }
		catch (e: any) { toast.error(e.message || 'No se pudo restaurar al miembro'); }
	}

	// --- Resolve-meetings dialog actions ---
	async function reassignOne(bookingId: string) {
		const hostId = resolveChoice[bookingId];
		if (!hostId) return;
		resolveBusy = true; resolveError = '';
		try {
			await teamApi.reassign(bookingId, hostId);
			resolveBookings = resolveBookings.filter((b) => b.id !== bookingId);
			await finishResolveIfDone();
		} catch (e) { resolveError = reassignErrorText(e); }
		finally { resolveBusy = false; }
	}

	async function cancelOne(bookingId: string) {
		if (!resolveReasonOk) return;
		resolveBusy = true; resolveError = '';
		try {
			await api.post(`/v1/bookings/${bookingId}/cancel`, { reason: resolveReason.trim() });
			resolveBookings = resolveBookings.filter((b) => b.id !== bookingId);
			await finishResolveIfDone();
		} catch (e: any) { resolveError = e.message; }
		finally { resolveBusy = false; }
	}

	async function cancelAllRemaining() {
		if (!resolveReasonOk) return;
		resolveBusy = true; resolveError = '';
		try {
			for (const b of [...resolveBookings]) {
				await api.post(`/v1/bookings/${b.id}/cancel`, { reason: resolveReason.trim() });
				resolveBookings = resolveBookings.filter((x) => x.id !== b.id);
			}
			await finishResolveIfDone();
		} catch (e: any) { resolveError = e.message; }
		finally { resolveBusy = false; }
	}

	async function finishResolveIfDone() {
		if (resolveBookings.length === 0 && resolveMember) {
			const id = resolveMember.id;
			resolveOpen = false;
			resolveMember = null;
			await doArchive(id);
		}
	}

	// --- Password reset ---
	function startReset(id: string) { resetTarget = id; resetPassword = ''; resetError = ''; resetOk = false; }
	function cancelReset() { resetTarget = null; resetPassword = ''; resetError = ''; resetOk = false; }

	async function submitReset(userId: string) {
		resetError = ''; resetOk = false;
		if (!resetPassword) { resetError = 'La contraseña es obligatoria.'; return; }
		resetting = true;
		try {
			await api.post(`/v1/users/${userId}/password`, { password: resetPassword });
			resetOk = true; resetPassword = '';
			setTimeout(() => { resetTarget = null; resetOk = false; }, 2000);
		} catch (e: any) { resetError = e.message; }
		finally { resetting = false; }
	}

	async function copyInviteUrl(url: string) {
		if (!(await copyText(url))) { toast.error('No se pudo copiar; selecciona el enlace y cópialo.'); return; }
		copied = true;
		setTimeout(() => { copied = false; }, 2000);
	}

	async function copyLink(url: string) {
		if (await copyText(url)) toast.success('Enlace copiado');
		else toast.error('No se pudo copiar; mantén pulsado el enlace para copiarlo.');
	}

	// --- Tipos predefinidos (PUT /v1/team/settings, owner) ---
	const typeName = (id: string) => ownerTypes.find((t) => t.id === id)?.name
		?? (settings?.mentoria_template?.id === id ? settings.mentoria_template.name : undefined)
		?? (settings?.soporte_template?.id === id ? settings.soporte_template.name : undefined)
		?? '';
	const settingsDirty = $derived(
		!!settings && (tplChoice !== (settings.mentoria_template?.id ?? '') || supChoice !== (settings.soporte_template?.id ?? ''))
	);

	function confirmSettings() {
		if (!settings) return;
		if (tplChoice && tplChoice === supChoice) {
			toast.error('Elige tipos distintos para Mentoría y Soporte.');
			return;
		}
		const lines: string[] = [];
		const oldT = settings.mentoria_template;
		if (tplChoice !== (oldT?.id ?? '')) {
			if (oldT) lines.push(`Las copias de «${oldT.name}» de cada mentor se desactivarán (sus reservas y enlaces se conservan; si vuelves a elegirla, se reactivan las mismas).`);
			if (tplChoice) lines.push(`Cada mentor recibirá su copia de «${typeName(tplChoice)}», con su propio enlace y los mismos datos, preguntas y textos de WhatsApp.`);
		}
		const oldS = settings.soporte_template;
		if (supChoice !== (oldS?.id ?? '')) {
			if (oldS) lines.push(`Las copias de «${oldS.name}» de cada persona de soporte se desactivarán (sus reservas y enlaces se conservan; si vuelves a elegirla, se reactivan las mismas).`);
			if (supChoice) lines.push(`Cada persona de soporte recibirá su copia de «${typeName(supChoice)}», con su propio enlace y los mismos datos, preguntas y textos de WhatsApp.`);
		}
		openConfirm({
			title: '¿Guardar los tipos predefinidos?',
			description: lines.join(' '),
			confirmText: 'Guardar',
			destructive: false,
			action: saveSettings
		});
	}

	// The PUT's warnings (fork_team_api.go teamWarnings), each as a Spanish sentence.
	function warningLines(w: TeamSettings['warnings']): string[] {
		if (!w) return [];
		const out: string[] = [];
		const n = (v: number, one: string, many: string) => (v === 1 ? one : many.replace('{n}', String(v)));
		if (w.copies_created > 0)
			out.push(`Se ${n(w.copies_created, 'creó 1 copia', 'crearon {n} copias')} (una por mentor o persona de soporte).`);
		if (w.copies_deactivated > 0)
			out.push(`Se ${n(w.copies_deactivated, 'desactivó 1 copia', 'desactivaron {n} copias')} (sus reservas y enlaces se conservan).`);
		if (w.mentoria_template_no_webhook)
			out.push('La plantilla de Mentoría no está en ningún webhook tuyo: sus sesiones no enviarán WhatsApp hasta que la añadas en Webhooks.');
		if (w.soporte_template_no_webhook ?? w.soporte_shared_no_webhook)
			out.push('La plantilla de Soporte no está en ningún webhook tuyo: sus sesiones no enviarán WhatsApp hasta que la añadas en Webhooks.');
		return out;
	}

	async function saveSettings() {
		savingSettings = true;
		try {
			const res = await teamApi.putSettings({
				mentoria_template_id: tplChoice || null,
				soporte_template_id: supChoice || null
			});
			applySettings(res);
			settingsWarnings = warningLines(res.warnings);
			toast.success('Tipos predefinidos guardados');
			await Promise.all([load(), loadOwnerTypes()]);
		} catch (e: any) {
			toast.error(e.message || 'No se pudieron guardar los tipos predefinidos');
		} finally {
			savingSettings = false;
		}
	}

	// --- Apariencia: color principal y foto de perfil (fork_member_appearance.go) ---
	// PATCH /v1/users/{id}/appearance, POST/DELETE /v1/users/{id}/avatar. Who may edit whom
	// comes from the server (can_edit_appearance): the owner → anyone, themselves included;
	// an admin → non-admin members and themselves; nobody else sees the controls.
	const DEFAULT_ACCENT = '#111827'; // the column default = "no colour of their own"
	const ACCENT_PRESETS: { value: string; label: string }[] = [
		{ value: '#4fd7ff', label: 'Turquesa Maestros 4x4' },
		{ value: '#6366f1', label: 'Índigo' },
		{ value: '#a855f7', label: 'Violeta' },
		{ value: '#ec4899', label: 'Rosa' },
		{ value: '#ef4444', label: 'Rojo' },
		{ value: '#f97316', label: 'Naranja' },
		{ value: '#eab308', label: 'Ámbar' },
		{ value: '#22c55e', label: 'Verde' }
	];
	// While the native picker is open (live preview) and while a save is in flight.
	let accentDraft = $state<Record<string, string>>({});
	// Only the latest save per person may update the card (quick swatch clicks).
	const accentSeq: Record<string, number> = {};
	let cropper = $state<ReturnType<typeof AvatarCropDialog> | undefined>(undefined);
	let cropTarget = $state<TeamMember | null>(null);
	let photoBusy = $state(false);

	const firstName = (m: TeamMember) => m.name.trim().split(/\s+/)[0] || m.name;
	function initials(name: string) {
		return (
			name
				.trim()
				.split(/\s+/)
				.map((p) => p[0] ?? '')
				.join('')
				.toUpperCase()
				.slice(0, 2) || '?'
		);
	}
	function patchMember(id: string, patch: Partial<TeamMember>) {
		members = members.map((x) => (x.id === id ? { ...x, ...patch } : x));
	}

	// What the booking pages show while the person has no colour of their own: a mentor's or
	// support person's link is a copy owned by the owner, so it falls back to the owner's
	// colour; anything else (the owner, people with no área) to the default.
	function usesOwnerFallback(m: TeamMember): boolean {
		return !m.is_owner && (m.area === 'mentoria' || m.area === 'soporte');
	}
	function fallbackAccent(m: TeamMember): string {
		if (usesOwnerFallback(m)) {
			const owner = members.find((x) => x.is_owner);
			if (owner?.accent_custom && owner.booking_accent) return owner.booking_accent;
		}
		return DEFAULT_ACCENT;
	}
	function shownAccent(m: TeamMember): string {
		return accentDraft[m.id] ?? (m.accent_custom && m.booking_accent ? m.booking_accent : fallbackAccent(m));
	}
	// Black or white text on the colour: the booking pages' own rule (booking_accent.go
	// accentForeground), so the preview chip reads like the real button.
	function accentText(color: string): string {
		const n = parseInt(color.slice(1), 16);
		if (color.length !== 7 || Number.isNaN(n)) return '#ffffff';
		const lin = (v: number) => {
			const c = v / 255;
			return c <= 0.04045 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
		};
		const l = 0.2126 * lin(n >> 16) + 0.7152 * lin((n >> 8) & 255) + 0.0722 * lin(n & 255);
		return l > 0.179 ? '#000000' : '#ffffff';
	}
	function previewAccent(m: TeamMember, value: string) {
		accentDraft = { ...accentDraft, [m.id]: value.toLowerCase() };
	}
	function dropDraft(id: string) {
		const rest = { ...accentDraft };
		delete rest[id];
		accentDraft = rest;
	}

	/** Saves a colour ("" = back to the default) and says so. */
	async function saveAccent(m: TeamMember, value: string) {
		const v = value.toLowerCase();
		if (v !== '' && m.accent_custom && v === m.booking_accent) {
			dropDraft(m.id);
			return;
		}
		const seq = (accentSeq[m.id] ?? 0) + 1;
		accentSeq[m.id] = seq;
		previewAccent(m, v === '' ? fallbackAccent(m) : v);
		try {
			const res = await teamApi.setAccent(m.id, v);
			if (accentSeq[m.id] !== seq) return;
			patchMember(m.id, { booking_accent: res.booking_accent, accent_custom: res.accent_custom });
			dropDraft(m.id);
			toast.success(v === '' ? `Color de ${firstName(m)} restablecido` : `Color de ${firstName(m)} guardado`);
		} catch (e: any) {
			if (accentSeq[m.id] !== seq) return;
			dropDraft(m.id);
			toast.error(e.message || 'No se pudo guardar el color');
		}
	}

	// Our own photo also sits in the sidebar: refresh the signed-in user.
	async function refreshMe(m: TeamMember) {
		if (m.id !== me?.id) return;
		try {
			currentUser.set(await api.get<User>('/v1/users/me'));
		} catch {
			/* the sidebar catches up on the next load */
		}
	}

	function changePhoto(m: TeamMember) {
		cropTarget = m;
		cropper?.pick();
	}
	async function uploadPhoto(data: FormData) {
		const m = cropTarget;
		if (!m) return;
		const res = await teamApi.uploadAvatar(m.id, data);
		// The server versions the URL (/avatars/{id}?v=…), so a replacement is a new URL
		// everywhere, after reloads too.
		patchMember(m.id, { avatar_url: res.avatar_url });
		toast.success(`Foto de ${firstName(m)} guardada`);
		await refreshMe(m);
	}
	function removePhoto(m: TeamMember) {
		openConfirm({
			title: `¿Quitar la foto de ${m.name}?`,
			description: 'Sus páginas de reserva mostrarán sus iniciales en lugar de la foto.',
			confirmText: 'Quitar foto',
			action: async () => {
				try {
					await teamApi.deleteAvatar(m.id);
					patchMember(m.id, { avatar_url: undefined });
					toast.success(`Foto de ${firstName(m)} quitada`);
					await refreshMe(m);
				} catch (e: any) {
					toast.error(e.message || 'No se pudo quitar la foto');
				}
			}
		});
	}

	// --- WhatsApp de cada persona (fork_member_whatsapp.go) ---
	// The owner sets anyone's number (themselves included); an admin a non-admin member's or
	// their own (can_edit_whatsapp, the server's matrix). Others only learn whether there is
	// one (has_whatsapp), never the number.
	async function saveMemberWhatsApp(m: TeamMember, phone: string | null) {
		const res = await memberWhatsAppApi.putUser(m.id, phone);
		patchMember(m.id, {
			whatsapp_phone: res.phone ?? undefined,
			whatsapp_country: res.country ?? undefined,
			has_whatsapp: !!res.phone
		});
		return res;
	}
	// --- Fork: copies of a person's host notices (owner only; fork_host_copies.go) ---
	// A helper gets a copy of a person's notices, with a header that says whose session it is
	// and that they are getting it too. The owner picks who follows whom.
	type CopyPerson = { id: string; name: string; has_whatsapp: boolean; phone?: string };
	let noticeCopies = $state<Record<string, CopyPerson[]>>({});
	let copyBusy = $state<Record<string, boolean>>({});
	const NO_PICK = '__none';

	async function loadNoticeCopies() {
		if (!$currentUser?.is_owner) return;
		const next: Record<string, CopyPerson[]> = {};
		for (const m of members) {
			if (m.archived || !attends(m)) continue;
			try {
				const res = await api.get<{ people: CopyPerson[] }>(`/v1/users/${m.id}/notice-copies`);
				next[m.id] = res.people ?? [];
			} catch {
				// Left out, so the block is hidden: shown as an empty list, adding someone would
				// save over the real one (the PUT replaces it).
			}
		}
		noticeCopies = next;
	}
	async function saveNoticeCopies(m: TeamMember, ids: string[]) {
		copyBusy = { ...copyBusy, [m.id]: true };
		try {
			const res = await api.put<{ people: CopyPerson[] }>(`/v1/users/${m.id}/notice-copies`, { user_ids: ids });
			noticeCopies = { ...noticeCopies, [m.id]: res.people ?? [] };
			toast.success(ids.length ? 'Listo: esa persona recibirá copia de sus avisos.' : 'Listo: ya nadie recibe copia de sus avisos.');
		} catch (e: any) {
			toast.error(e?.message || 'No se pudo guardar.');
		} finally {
			copyBusy = { ...copyBusy, [m.id]: false };
		}
	}
	// Whose notices this person also receives (the reverse of the lists above), for their card.
	function followsOf(m: TeamMember): TeamMember[] {
		return members.filter((o) => o.id !== m.id && (noticeCopies[o.id] ?? []).some((p) => p.id === m.id));
	}
	function copyCandidates(m: TeamMember): TeamMember[] {
		const have = new Set((noticeCopies[m.id] ?? []).map((p) => p.id));
		return members.filter((o) => o.id !== m.id && !o.archived && !have.has(o.id));
	}

	// Who the notices are for: whoever attends sessions (an área) and the owner (T and S are
	// the owner's links).
	function attends(m: TeamMember): boolean {
		return m.is_owner || m.area === 'mentoria' || m.area === 'soporte';
	}
	function missingWhatsApp(m: TeamMember): boolean {
		return !m.archived && attends(m) && m.has_whatsapp === false;
	}

	function bookUrl(slug: string) {
		return `${window.location.origin}/book/${slug}`;
	}

	function roleBadge(m: TeamMember): { label: string; variant: 'default' | 'secondary' | 'outline' } {
		if (m.is_owner) return { label: 'Propietario', variant: 'default' };
		if (m.is_admin) return { label: 'Administrador', variant: 'secondary' };
		if (m.area === 'mentoria') return { label: 'Mentor', variant: 'outline' };
		if (m.area === 'soporte') return { label: 'Soporte', variant: 'outline' };
		return { label: 'Sin área', variant: 'outline' };
	}

	// "Sin horario" note on a card: only when the missing hours cost something - a mentor or
	// support person (any tier) whose personal link would show no times.
	function noHoursNote(m: TeamMember): string {
		if (m.archived || m.has_availability !== false || !m.personal_link) return '';
		if (m.area === 'mentoria' || m.area === 'soporte') return 'Sin horario: su enlace aún no muestra horarios';
		return '';
	}

	function authBadge(m: TeamMember): string[] {
		const badges: string[] = [];
		if (m.provider === 'google') badges.push('Google');
		else if (m.provider === 'microsoft') badges.push('Microsoft');
		if (m.email_login) badges.push('Correo');
		return badges;
	}

	function fmtDate(iso: string) {
		return new Date(iso).toLocaleDateString(undefined, { dateStyle: 'medium' });
	}
	// A session's time, in the signed-in user's profile zone like the Reservas list.
	function fmtDateTime(iso: string) {
		return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone: displayZone($prefs) });
	}
	function daysLeft(iso: string) {
		const diff = new Date(iso).getTime() - Date.now();
		return Math.max(0, Math.ceil(diff / 86_400_000));
	}
</script>

<!-- Fork: a template's copies count and its own link (Mentoría and Soporte alike). -->
{#snippet templateMeta(slug: string, n: number, per: string)}
	<p class="text-xs text-muted-foreground">
		{n === 1 ? `1 copia (${per})` : `${n} copias (${per})`} ·
		<a href={bookUrl(slug)} target="_blank" rel="noopener noreferrer" class="break-all underline">/book/{slug}</a>
	</p>
{/snippet}

<!-- Fork: every personal link of a template (owner only: copy_links is absent for admins). -->
{#snippet copyLinkList(title: string, links: CopyLink[] | undefined)}
	{#if links && links.length > 0}
		<div class="space-y-1.5 border-t pt-4">
			<p class="text-sm font-medium">{title}</p>
			<ul class="space-y-1.5">
				{#each links as l (l.slug)}
					<li class="flex flex-col gap-1 rounded-md border px-3 py-2 sm:flex-row sm:items-center sm:justify-between">
						<div class="min-w-0">
							<p class="text-sm font-medium">{l.mentor_name}{#if !l.active}<span class="ml-1.5 text-xs font-normal text-muted-foreground">(inactiva)</span>{/if}</p>
							<a href={l.url} target="_blank" rel="noopener noreferrer" class="break-all text-xs text-primary hover:underline">{l.url}</a>
						</div>
						<Button variant="outline" size="sm" class="self-start sm:self-auto" onclick={() => copyLink(l.url)}>Copiar enlace</Button>
					</li>
				{/each}
			</ul>
		</div>
	{/if}
{/snippet}

<ConfirmDialog
	bind:open={confirmOpen}
	title={confirmTitle}
	description={confirmDescription}
	confirmText={confirmActionText}
	cancelText="Cancelar"
	destructive={confirmDestructive}
	onConfirm={() => pendingAction?.()}
/>

<!-- Resolve-meetings dialog (shown when archiving a member with upcoming bookings) -->
<Dialog.Root bind:open={resolveOpen}>
	<Dialog.Content class="max-w-[calc(100%-2rem)] rounded-lg sm:max-w-2xl">
		<Dialog.Header>
			<Dialog.Title>Resolver las próximas reuniones de {resolveMember?.name}</Dialog.Title>
			<Dialog.Description>
				Quedan {resolveBookings.length} reunión{resolveBookings.length === 1 ? '' : 'es'} próxima{resolveBookings.length === 1 ? '' : 's'} por resolver.
				Pasa cada una a otra persona de su área o cancélala. Cuando todas estén resueltas, el miembro se archivará automáticamente.
			</Dialog.Description>
		</Dialog.Header>

		{#if resolveError}
			<p class="rounded-md bg-destructive/10 px-3 py-2 text-sm text-destructive" role="alert">{resolveError}</p>
		{/if}

		<div class="max-h-[50vh] space-y-2 overflow-y-auto">
			{#each resolveBookings as b (b.id)}
				{@const cands = candidatesOf(b.id)}
				{@const cstate = resolveCandidates[b.id]}
				<div class="rounded-lg border p-3">
					<div class="mb-2">
						<p class="text-sm font-medium">{b.event_type_name}</p>
						<p class="text-xs text-muted-foreground">
							{fmtDateTime(b.start_at)} · {b.attendee_name || b.attendee_email || 'asistente'}
						</p>
					</div>
					{#if cstate === 'loading' || cstate === undefined}
						<p class="mb-2 text-xs text-muted-foreground">Buscando personas del área…</p>
					{:else if cstate === 'error'}
						<p class="mb-2 text-xs text-destructive">No se pudo cargar quién puede atenderla. Puedes cancelarla o cerrar y volver a intentarlo.</p>
					{:else if cands.length === 0}
						<p class="mb-2 text-xs text-muted-foreground">No hay otra persona del área disponible: solo puede cancelarse.</p>
					{/if}
					<div class="flex flex-wrap items-center gap-2">
						{#if cands.length > 0}
							<Select.Root
								type="single"
								value={resolveChoice[b.id] ?? ''}
								onValueChange={(v) => { resolveChoice = { ...resolveChoice, [b.id]: v ?? '' }; }}
								disabled={resolveBusy}
							>
								<Select.Trigger class="w-full min-w-40 sm:w-fit">
									{cands.find((t) => t.id === resolveChoice[b.id])?.name ?? 'Elegir persona…'}
								</Select.Trigger>
								<Select.Content>
									{#each cands as t (t.id)}
										<Select.Item value={t.id} label={t.name}>{t.name}</Select.Item>
									{/each}
								</Select.Content>
							</Select.Root>
							<Button size="sm" variant="outline" class="h-8" disabled={resolveBusy || !resolveChoice[b.id]} onclick={() => reassignOne(b.id)}>
								{resolveChoice[b.id] ? `Pasar a ${cands.find((t) => t.id === resolveChoice[b.id])?.name ?? 'otra persona'}` : 'Pasar a otra persona'}
							</Button>
						{/if}
						<Button size="sm" variant="ghost" class="h-8 text-destructive hover:text-destructive" disabled={resolveBusy || !resolveReasonOk} onclick={() => cancelOne(b.id)}>
							Cancelar reunión
						</Button>
					</div>
				</div>
			{/each}
		</div>

		<div class="space-y-1.5">
			<Label for="resolve-reason">Motivo si cancelas <span class="font-normal text-muted-foreground">(obligatorio para cancelar: el cliente lo verá en el aviso de WhatsApp y en el correo)</span></Label>
			<Textarea
				id="resolve-reason"
				bind:value={resolveReason}
				rows={2}
				maxlength={300}
				aria-describedby={resolveReasonOk ? undefined : 'resolve-reason-hint'}
				placeholder="Por ejemplo: la persona que te atendía ya no está disponible"
				class="text-base sm:text-sm"
			/>
			{#if !resolveReasonOk}
				<p id="resolve-reason-hint" class="text-xs text-muted-foreground">Para cancelar, escribe el motivo (al menos 3 letras). Pasar a otra persona no lo necesita.</p>
			{/if}
		</div>

		<Dialog.Footer class="mt-2 gap-2 sm:justify-between">
			<Button variant="ghost" class="text-destructive hover:text-destructive" disabled={resolveBusy || !resolveReasonOk} onclick={cancelAllRemaining}>
				Cancelar todas las pendientes
			</Button>
			<Button variant="outline" disabled={resolveBusy} onclick={() => { resolveOpen = false; resolveMember = null; }}>
				Terminar después
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

<svelte:head><title>Miembros — Calnode</title></svelte:head>

<div class="mb-8 flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
	<div>
		<h1 class="text-2xl font-semibold tracking-tight">Miembros</h1>
		<p class="mt-1 text-sm text-muted-foreground">Administra los miembros, roles e invitaciones del espacio de trabajo.</p>
	</div>
	{#if $currentUser?.is_admin}
		<Button class="w-full sm:w-auto" onclick={() => { showInvite = !showInvite; inviteError = ''; inviteResult = null; }}>
			{showInvite ? 'Cancelar' : 'Invitar miembro'}
		</Button>
	{/if}
</div>

{#if showInvite}
	<div class="mb-6 rounded-lg border bg-card p-4 sm:p-6">
		<h2 class="mb-4 text-sm font-semibold">Invitar a un miembro</h2>

		{#if inviteResult}
			<div class="mb-4 rounded-lg border border-amber-200 bg-amber-50 p-4">
				<p class="mb-1 text-sm font-semibold text-amber-900">Enlace de invitación generado</p>
				<p class="mb-3 text-xs text-amber-800">{inviteResult.note}</p>
				{#if inviteResult.email_sent}
					<p class="mb-3 text-xs text-amber-700">Se ha enviado un correo de invitación a {inviteResult.email}.</p>
				{:else}
					<p class="mb-3 text-xs text-amber-700">SMTP no está configurado — comparte este enlace directamente con {inviteResult.email}.</p>
				{/if}
				<div class="flex flex-col gap-2 sm:flex-row sm:items-center">
					<code class="min-w-0 flex-1 overflow-x-auto rounded border bg-white px-2 py-1.5 font-mono text-xs text-gray-800">{inviteResult.invite_url}</code>
					<Button variant="outline" size="sm" class="self-start sm:self-auto" onclick={() => copyInviteUrl(inviteResult!.invite_url)}>
						{copied ? '¡Copiado!' : 'Copiar enlace'}
					</Button>
				</div>
			</div>
		{/if}

		{#if inviteError}<p class="mb-3 rounded-md bg-destructive/10 px-3 py-2 text-sm text-destructive">{inviteError}</p>{/if}

		<div class="mb-4 grid grid-cols-1 gap-4 sm:grid-cols-[minmax(0,1fr)_14rem]">
			<div class="space-y-1.5">
				<Label for="inv-email">Correo electrónico</Label>
				<Input id="inv-email" type="email" bind:value={inviteEmail} placeholder="miembro@ejemplo.com"
					onkeydown={(e) => e.key === 'Enter' && sendInvite()} />
			</div>
			<div class="space-y-1.5">
				<Label for="inv-role">Rol</Label>
				<Select.Root type="single" value={inviteRole} onValueChange={(v) => { if (v) inviteRole = v as InviteRole; }}>
					<Select.Trigger id="inv-role" class="w-full">{INVITE_ROLE_LABELS[inviteRole]}</Select.Trigger>
					<Select.Content>
						<Select.Item value="mentoria" label="Mentor">Mentor</Select.Item>
						<Select.Item value="soporte" label="Soporte">Soporte</Select.Item>
						{#if isOwnerViewer}
							<Select.Item value="admin" label="Administrador">Administrador</Select.Item>
						{/if}
					</Select.Content>
				</Select.Root>
			</div>
		</div>

		<Button onclick={sendInvite} disabled={inviting}>
			{inviting ? 'Generando…' : 'Generar enlace de invitación'}
		</Button>
	</div>
{/if}

{#if error}<p class="mb-4 rounded-md bg-destructive/10 px-3 py-2 text-sm text-destructive">{error}</p>{/if}

{#if loading}
	<p class="py-8 text-sm text-muted-foreground">Cargando…</p>
{:else}
	<div class="mb-8">
		<div class="mb-3 flex items-center justify-between">
			<h2 class="text-sm font-semibold uppercase tracking-wide text-muted-foreground">Miembros</h2>
			{#if $currentUser?.is_admin}
				<button class="text-xs text-muted-foreground hover:text-foreground" onclick={toggleArchived}>
					{showArchived ? 'Ocultar archivados' : 'Mostrar archivados'}
				</button>
			{/if}
		</div>
		{#if members.length === 0}
			<div class="rounded-lg border border-dashed bg-card p-8 text-center">
				<p class="text-sm text-muted-foreground">Aún no hay miembros.</p>
			</div>
		{:else}
			<!-- Fork: one card per person (the 6-column table clipped the controls at 375 px). -->
			<div class="overflow-hidden rounded-lg border bg-card">
				<ul class="divide-y">
					{#each members as m (m.id)}
						{@const rb = roleBadge(m)}
						<li class="space-y-3 p-4 transition-colors hover:bg-muted/20 {m.archived ? 'opacity-60' : ''}">
							<div class="flex items-start gap-3">
								<Avatar.Root class="size-8 text-xs font-semibold">
									<Avatar.Image src={m.avatar_url} alt={m.name} class="object-cover" />
									<Avatar.Fallback>{initials(m.name)}</Avatar.Fallback>
								</Avatar.Root>
								<div class="min-w-0 flex-1">
									<p class="break-words font-medium">
										{m.name}
										{#if m.id === $currentUser?.id}<span class="text-xs text-muted-foreground">(tú)</span>{/if}
									</p>
									<p class="break-all text-xs text-muted-foreground">{m.email}</p>
									<div class="mt-1.5 flex flex-wrap items-center gap-1.5">
										<Badge variant={rb.variant}>{rb.label}</Badge>
										{#if (m.is_owner || m.is_admin) && (m.area === 'mentoria' || m.area === 'soporte')}
											<Badge variant="outline" class="text-xs">Atiende {AREA_LABELS[m.area]}</Badge>
										{/if}
										{#if m.archived}<Badge variant="outline" class="text-xs text-muted-foreground">Archivado</Badge>{/if}
										{#if missingWhatsApp(m)}
											<Badge variant="outline" class="border-amber-300 text-xs text-amber-800 dark:border-amber-800 dark:text-amber-300">Sin WhatsApp</Badge>
										{/if}
										{#each m.teams as tm}
											<Badge variant="secondary" class="text-xs">{tm.name}</Badge>
										{/each}
										{#each authBadge(m) as b}
											<Badge variant="outline" class="text-xs">{b}</Badge>
										{/each}
										<span class="text-xs text-muted-foreground">Se unió el {fmtDate(m.created_at)}</span>
									</div>
								</div>
							</div>

							{#if noHoursNote(m)}
								<p class="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300">
									{noHoursNote(m)}{#if m.id === $currentUser?.id}. <a href="{base}/availability" class="font-medium underline">Poner mi disponibilidad</a>{/if}
								</p>
							{/if}

							{#if m.personal_link && !m.archived}
								<div class="flex flex-col gap-1.5 rounded-md border bg-background px-3 py-2 sm:flex-row sm:items-center sm:justify-between">
									<div class="min-w-0">
										<p class="text-xs font-medium text-muted-foreground">
											Enlace personal{#if !m.personal_link.active}<span class="ml-1 font-normal">(inactivo)</span>{/if}
										</p>
										<a href={m.personal_link.url} target="_blank" rel="noopener noreferrer" class="break-all text-sm text-primary hover:underline">{m.personal_link.url}</a>
									</div>
									<Button variant="outline" size="sm" class="self-start sm:self-auto" onclick={() => copyLink(m.personal_link!.url)}>Copiar enlace</Button>
								</div>
							{/if}

							{#if canEditTransition(m)}
								{@const cur = transitionChoice(m)}
								<div class="flex flex-col gap-2 rounded-md border bg-background px-3 py-2 sm:flex-row sm:items-center sm:justify-between">
									<div class="min-w-0">
										<Label for="transition-{m.id}" class="text-xs font-medium text-muted-foreground">Tiempo entre sesiones</Label>
										<p class="mt-0.5 text-xs text-muted-foreground">{transitionCadence(m)}</p>
									</div>
									<Select.Root type="single" value={cur} onValueChange={(v) => changeTransition(m, v)} disabled={!!transitionBusy[m.id]}>
										<Select.Trigger id="transition-{m.id}" class="w-full sm:w-52">{transitionLabel(cur)}</Select.Trigger>
										<Select.Content>
											<Select.Item value={TEMPLATE_CHOICE} label={transitionLabel(TEMPLATE_CHOICE)}>{transitionLabel(TEMPLATE_CHOICE)}</Select.Item>
											{#each TRANSITION_CHOICES as c}
												<Select.Item value={String(c)} label={transitionLabel(String(c))}>{transitionLabel(String(c))}</Select.Item>
											{/each}
										</Select.Content>
									</Select.Root>
								</div>
							{/if}

							{#if m.can_edit_whatsapp && !m.archived}
								<div class="space-y-2 rounded-md border bg-background px-3 py-3">
									<p class="text-xs font-medium text-muted-foreground">WhatsApp para los avisos de {m.id === me?.id ? 'tus' : 'sus'} sesiones</p>
									<WhatsAppNumberField
										id="wa-{m.id}"
										self={m.id === me?.id}
										personName={m.name}
										phone={m.whatsapp_phone ?? null}
										country={m.whatsapp_country ?? null}
										zone={m.timezone}
										save={(phone) => saveMemberWhatsApp(m, phone)}
									/>
								</div>
							{:else if $currentUser?.is_admin && !m.archived && attends(m) && m.has_whatsapp}
								<p class="text-xs text-muted-foreground">Tiene WhatsApp para los avisos (lo cambian esta persona o el propietario).</p>
							{/if}

							{#if isOwnerViewer && !m.archived && followsOf(m).length}
								<p class="rounded-md border border-sky-300 bg-sky-50 px-3 py-2 text-xs text-sky-900 dark:border-sky-800 dark:bg-sky-950 dark:text-sky-100">
									Además recibe una copia de los avisos de las sesiones de {followsOf(m).map((o) => o.name).join(' y ')}, con un título que dice de quién es cada sesión.
								</p>
							{/if}

							{#if isOwnerViewer && !m.archived && attends(m) && noticeCopies[m.id]}
								<div class="space-y-2 rounded-md border bg-background px-3 py-3">
									<p class="text-xs font-medium text-muted-foreground">Copia de los avisos de {m.id === me?.id ? 'tus' : 'sus'} sesiones</p>
									<p class="text-xs text-muted-foreground">
										Quien elijas recibe también cada aviso de {m.id === me?.id ? 'tus' : 'sus'} sesiones (agendada, 5 minutos antes, cancelada, pasada a otra persona). El mensaje dice que el aviso es de {m.id === me?.id ? 'ti' : 'esta persona'} y que también le llegó, y 5 minutos antes le pide llamarle.
									</p>
									{#each noticeCopies[m.id] as c (c.id)}
										<div class="flex flex-wrap items-center justify-between gap-2 text-sm">
											<span>
												{c.name}{#if c.phone}<span class="ml-2 font-mono text-xs text-muted-foreground">{c.phone}</span>{/if}
												{#if !c.has_whatsapp}<span class="text-xs text-amber-700">· sin WhatsApp, no le llega nada</span>{/if}
											</span>
											<Button size="sm" variant="ghost" class="text-destructive hover:text-destructive" disabled={copyBusy[m.id]}
												onclick={() => saveNoticeCopies(m, noticeCopies[m.id].filter((x) => x.id !== c.id).map((x) => x.id))}>Quitar</Button>
										</div>
									{/each}
									{#if copyCandidates(m).length && noticeCopies[m.id].length < 5}
										<Select.Root type="single" value={NO_PICK} disabled={copyBusy[m.id]}
											onValueChange={(v) => { if (v && v !== NO_PICK) saveNoticeCopies(m, [...noticeCopies[m.id].map((x) => x.id), v]); }}>
											<Select.Trigger class="w-full sm:w-72">Añadir a una persona…</Select.Trigger>
											<Select.Content>
												{#each copyCandidates(m) as o (o.id)}
													<Select.Item value={o.id} label={o.name}>{o.name}</Select.Item>
												{/each}
											</Select.Content>
										</Select.Root>
									{/if}
								</div>
							{/if}

							{#if m.can_edit_appearance}
								{@const accent = shownAccent(m)}
								<div class="space-y-3 rounded-md border bg-background px-3 py-3">
									<p class="text-xs font-medium text-muted-foreground">Apariencia</p>
									<div class="flex items-center gap-3">
										<Avatar.Root class="size-12 text-base font-semibold">
											<Avatar.Image src={m.avatar_url} alt={m.name} class="object-cover" />
											<Avatar.Fallback>{initials(m.name)}</Avatar.Fallback>
										</Avatar.Root>
										<div class="flex flex-wrap gap-1.5">
											<Button size="sm" variant="outline" disabled={photoBusy} onclick={() => changePhoto(m)}>
												{photoBusy && cropTarget?.id === m.id ? 'Subiendo…' : 'Cambiar foto'}
											</Button>
											{#if m.avatar_url}
												<Button size="sm" variant="ghost" class="text-destructive hover:text-destructive" disabled={photoBusy} onclick={() => removePhoto(m)}>Quitar foto</Button>
											{/if}
										</div>
									</div>
									<div class="space-y-2">
										<div class="flex flex-wrap items-center justify-between gap-2">
											<Label for="accent-{m.id}" class="text-xs">Color principal</Label>
											<span
												class="inline-flex max-w-full items-center truncate rounded-full px-3 py-1 text-xs font-semibold shadow-xs transition-colors"
												style="background-color: {accent}; color: {accentText(accent)};"
												aria-hidden="true"
											>Reservar con {firstName(m)}</span>
										</div>
										<div class="flex flex-wrap items-center gap-2">
											<input
												id="accent-{m.id}"
												type="color"
												value={accent}
												oninput={(e) => previewAccent(m, e.currentTarget.value)}
												onchange={(e) => saveAccent(m, e.currentTarget.value)}
												class="h-8 w-11 shrink-0 cursor-pointer rounded-md border bg-background p-0.5"
												title="Elegir otro color"
											/>
											<!-- Preset swatches: shadcn has no colour picker, so these are plain
											     buttons with a visible focus ring and aria-pressed. -->
											{#each ACCENT_PRESETS as p (p.value)}
												<button
													type="button"
													class="size-7 shrink-0 cursor-pointer rounded-full border border-black/10 ring-offset-2 ring-offset-background transition-transform hover:scale-110 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring aria-pressed:ring-2 aria-pressed:ring-foreground dark:border-white/20"
													style="background-color: {p.value};"
													aria-pressed={accent === p.value}
													aria-label="{p.label} para {m.name}"
													title={p.label}
													onclick={() => saveAccent(m, p.value)}
												></button>
											{/each}
										</div>
										<div class="flex flex-wrap items-center gap-x-2 gap-y-1">
											<p class="text-xs text-muted-foreground">
												{#if m.accent_custom}
													<span class="font-mono">{m.booking_accent}</span> · se usa en sus páginas de reserva.
												{:else if usesOwnerFallback(m)}
													Sin color propio: su enlace usa el color del propietario.
												{:else}
													Sin color propio: se usa el color predeterminado.
												{/if}
											</p>
											{#if m.accent_custom}
												<Button size="xs" variant="ghost" onclick={() => saveAccent(m, '')}>Restablecer</Button>
											{/if}
										</div>
									</div>
								</div>
							{/if}

							{#if $currentUser?.is_admin}
								<div class="flex flex-wrap items-end gap-2">
									{#if m.archived}
										{#if m.archived_by_name}
											<span class="text-xs text-muted-foreground">Archivado por {m.archived_by_name}</span>
										{/if}
										<!-- Owner can restore anyone; an admin only members they archived. -->
										{#if $currentUser.is_owner || m.archived_by === $currentUser.id}
											<Button size="sm" variant="outline" onclick={() => restoreMember(m)}>Restaurar</Button>
										{/if}
									{:else if resetTarget === m.id}
										<div class="flex w-full flex-wrap items-center gap-1.5">
											{#if resetOk}
												<span class="text-xs font-medium text-green-600">Contraseña actualizada</span>
											{:else}
												<Input type="password" bind:value={resetPassword} placeholder="Nueva contraseña"
													class="h-8 w-full text-base sm:w-44 sm:text-xs" onkeydown={(e) => e.key === 'Enter' && submitReset(m.id)} />
												<Button size="sm" variant="outline" onclick={() => submitReset(m.id)} disabled={resetting}>
													{resetting ? '…' : 'Guardar'}
												</Button>
												<Button size="sm" variant="ghost" onclick={cancelReset}>Cancelar</Button>
												{#if resetError}<span class="w-full text-xs text-destructive">{resetError}</span>{/if}
											{/if}
										</div>
									{:else}
										{#if canEditRole(m)}
											<div class="space-y-1">
												<p class="text-xs text-muted-foreground">Rol</p>
												<Select.Root type="single" bind:value={() => uiRole(m), (v) => changeRole(m, v)}>
													<Select.Trigger class="h-8 w-fit min-w-36 text-xs" aria-label="Rol de {m.name}">{UI_ROLE_LABELS[uiRole(m)]}</Select.Trigger>
													<Select.Content>
														{#each roleOptionsFor() as r (r)}
															<Select.Item value={r} label={UI_ROLE_LABELS[r]}>{UI_ROLE_LABELS[r]}</Select.Item>
														{/each}
													</Select.Content>
												</Select.Root>
											</div>
										{/if}
										{#if ownerLinks(m).length > 0}
											{@const links = ownerLinks(m)}
											<p class="w-full text-xs text-muted-foreground">
												Tus enlaces:
												{#each links as l, i (l.slug)}{#if i > 0}{i === links.length - 1 ? ' y ' : ', '}{/if}<a href={bookUrl(l.slug)} target="_blank" rel="noopener noreferrer" class="font-medium text-foreground underline">{l.name}</a>{/each}
											</p>
										{/if}
										{#if showAlso(m)}
											<div class="space-y-1">
												<p class="text-xs text-muted-foreground">También atiende</p>
												<Select.Root type="single" bind:value={() => areaOf(m) || 'none', (v) => changeAlso(m, v)}>
													<Select.Trigger class="h-8 w-fit min-w-32 text-xs" aria-label="También atiende ({m.name})">{alsoLabel(areaOf(m))}</Select.Trigger>
													<Select.Content>
														{#each alsoOptions(m) as a (a || 'none')}
															<Select.Item value={a || 'none'} label={alsoLabel(a)}>{alsoLabel(a)}</Select.Item>
														{/each}
													</Select.Content>
												</Select.Root>
											</div>
										{/if}
										{#if m.id !== $currentUser.id}
											{#if $currentUser.is_owner && !m.is_owner}
												<Button size="sm" variant="ghost" onclick={() => confirmTransfer(m)}>Transferir propiedad</Button>
											{/if}
											<!-- Reset password + Archive only on members this viewer may manage:
											     never the owner; another admin only if the viewer is the owner. -->
											{#if !m.is_owner && (!m.is_admin || $currentUser.is_owner)}
												<Button size="sm" variant="ghost" onclick={() => startReset(m.id)}>Restablecer contraseña</Button>
												<Button size="sm" variant="ghost" class="text-destructive hover:text-destructive" onclick={() => startArchive(m)}>Archivar</Button>
											{/if}
										{/if}
									{/if}
								</div>
							{/if}
						</li>
					{/each}
				</ul>
			</div>
			{#if $currentUser?.is_admin}
				<p class="mt-2 text-xs text-muted-foreground">
					<span class="font-medium">Mentor</span>: atiende la Mentoría con su propio enlace personal.
					<span class="font-medium">Soporte</span>: atiende el Soporte con su propio enlace personal.
					<span class="font-medium">Sin área</span>: no atiende los tipos predefinidos. Cada persona ve solo sus reservas;
					el propietario y los administradores ven todas y pueden pasarlas a otra persona de la misma área.
				</p>
			{/if}
		{/if}
	</div>

	<!-- Fork: the two predefined types (owner edits, admins read). -->
	{#if $currentUser?.is_admin}
		<div class="mb-8">
			<h2 class="mb-3 text-sm font-semibold uppercase tracking-wide text-muted-foreground">Tipos predefinidos</h2>
			<div class="space-y-4 rounded-lg border bg-card p-4 sm:p-6">
				{#if settingsError && !settings}
					<div class="flex flex-col gap-2 rounded-md bg-destructive/10 px-3 py-2 sm:flex-row sm:items-center sm:justify-between" role="alert">
						<p class="text-sm text-destructive">No se pudieron cargar los tipos predefinidos.</p>
						<Button variant="outline" size="sm" onclick={loadSettings}>Reintentar</Button>
					</div>
				{:else if !settings}
					<p class="text-sm text-muted-foreground">Cargando…</p>
				{:else}
					{@const canEdit = settings.can_edit && isOwnerViewer}
					<div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
						<div class="min-w-0 space-y-1.5">
							<p class="text-sm font-medium">Plantilla de Mentoría <span class="font-normal text-muted-foreground">(cada mentor recibe su copia)</span></p>
							{#if canEdit}
								<Select.Root type="single" value={tplChoice || 'none'} onValueChange={(v) => (tplChoice = !v || v === 'none' ? '' : v)} disabled={savingSettings}>
									<Select.Trigger class="w-full" aria-label="Plantilla de Mentoría">{tplChoice ? typeName(tplChoice) || 'Tipo actual' : 'Ninguna'}</Select.Trigger>
									<Select.Content>
										<Select.Item value="none" label="Ninguna">Ninguna</Select.Item>
										{#each ownerTypes as t (t.id)}
											<Select.Item value={t.id} label={t.name} disabled={t.id === supChoice}>{t.name}</Select.Item>
										{/each}
									</Select.Content>
								</Select.Root>
							{:else}
								<p class="text-sm">{settings.mentoria_template?.name ?? 'Ninguna'}</p>
							{/if}
							{#if settings.mentoria_template}
								{@render templateMeta(settings.mentoria_template.slug, settings.mentoria_template.copies, 'una por mentor')}
							{/if}
						</div>
						<div class="min-w-0 space-y-1.5">
							<p class="text-sm font-medium">Plantilla de Soporte <span class="font-normal text-muted-foreground">(cada persona de soporte recibe su copia)</span></p>
							{#if canEdit}
								<Select.Root type="single" value={supChoice || 'none'} onValueChange={(v) => (supChoice = !v || v === 'none' ? '' : v)} disabled={savingSettings}>
									<Select.Trigger class="w-full" aria-label="Plantilla de Soporte">{supChoice ? typeName(supChoice) || 'Tipo actual' : 'Ninguna'}</Select.Trigger>
									<Select.Content>
										<Select.Item value="none" label="Ninguna">Ninguna</Select.Item>
										{#each ownerTypes as t (t.id)}
											<Select.Item value={t.id} label={t.name} disabled={t.id === tplChoice}>{t.name}</Select.Item>
										{/each}
									</Select.Content>
								</Select.Root>
							{:else}
								<p class="text-sm">{settings.soporte_template?.name ?? 'Ninguna'}</p>
							{/if}
							{#if settings.soporte_template}
								{@render templateMeta(settings.soporte_template.slug, settings.soporte_template.copies, 'una por persona de soporte')}
							{/if}
						</div>
					</div>
					{#if canEdit}
						<p class="text-xs text-muted-foreground">
							Solo aparecen tus tipos de atención con la sala de video integrada. Los tipos predefinidos solo los edita el propietario;
							cada miembro puede crear además sus propios tipos.
						</p>
						<div class="flex justify-end">
							<Button onclick={confirmSettings} disabled={!settingsDirty || savingSettings}>
								{savingSettings ? 'Guardando…' : 'Guardar tipos predefinidos'}
							</Button>
						</div>
					{:else}
						<p class="text-xs text-muted-foreground">Predefinido por el propietario: solo él puede cambiarlos.</p>
					{/if}
					{#if settingsWarnings.length > 0}
						<ul class="space-y-1 rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300" role="status">
							{#each settingsWarnings as w}<li>{w}</li>{/each}
						</ul>
					{/if}
					{@render copyLinkList('Enlaces de los mentores', settings.mentoria_template?.copy_links)}
					{@render copyLinkList('Enlaces del personal de soporte', settings.soporte_template?.copy_links)}
				{/if}
			</div>
		</div>
	{/if}

	<!-- Pending invites -->
	{#if $currentUser?.is_admin && invites.length > 0}
		<div>
			<h2 class="mb-3 text-sm font-semibold uppercase tracking-wide text-muted-foreground">Invitaciones pendientes</h2>
			<div class="overflow-hidden rounded-lg border bg-card">
				<ul class="divide-y">
					{#each invites as inv (inv.id)}
						<li class="flex flex-col gap-2 p-4 transition-colors hover:bg-muted/20 sm:flex-row sm:items-center sm:justify-between">
							<div class="min-w-0">
								<div class="flex flex-wrap items-center gap-1.5">
									<p class="break-all text-sm font-medium">{inv.email}</p>
									{#if inv.role}
										<Badge variant="outline" class="text-xs">{INVITE_ROLE_LABELS[inv.role] ?? inv.role}</Badge>
									{:else}
										<Badge variant="outline" class="text-xs text-muted-foreground">Sin rol</Badge>
									{/if}
								</div>
								<p class="text-xs text-muted-foreground">
									Vence el {fmtDate(inv.expires_at)} ({daysLeft(inv.expires_at)}d restantes)
								</p>
							</div>
							<div class="flex flex-wrap gap-1">
								<Button size="sm" variant="ghost" onclick={() => resendInvite(inv.id)}>Reenviar</Button>
								<Button size="sm" variant="ghost" class="text-destructive hover:text-destructive" onclick={() => revokeInvite(inv.id)}>Revocar</Button>
							</div>
						</li>
					{/each}
				</ul>
			</div>
			<p class="mt-2 text-xs text-muted-foreground">
				Reenviar genera un enlace nuevo, reinicia el vencimiento de 7 días y lo vuelve a enviar por correo — el enlace anterior deja de funcionar.
			</p>
		</div>
	{/if}
{/if}

<!-- Fork: the shared photo picker + crop dialog (the profile page uses the same one). -->
<AvatarCropDialog bind:this={cropper} bind:busy={photoBusy} upload={uploadPhoto} replacing={!!cropTarget?.avatar_url} />
