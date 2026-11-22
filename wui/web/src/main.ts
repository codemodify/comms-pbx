// comms-pbx's web UI: the PBX pbxd keeps, in a browser, as the terminal
// UI shows it. The page connects to pbxd through pbx-wui, which serves it
// and passes its WebSocket (/clients, beside it) on to pbxd, signs in
// there, keeps the token in this browser, and
// shows the pages the caller's role has: the PBX's objects, Check, Trace,
// Users, Audit, Tenants for providers, and Me for everyone signed in.

import { connect, NotConnectedError, RefusedError, RemoteError, type Connection } from "app-client-typescript";
import * as api from "./pbxapi.ts";

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

// h makes an element: h("td", {class: "id"}, "text", child).
function h<K extends keyof HTMLElementTagNameMap>(tag: K, attrs: Record<string, string | boolean | ((e: Event) => void)> = {}, ...children: (Node | string | null | undefined)[]): HTMLElementTagNameMap[K] {
	const element = document.createElement(tag);
	for (const [name, value] of Object.entries(attrs)) {
		if (typeof value === "function") element.addEventListener(name, value);
		else if (value === true) element.setAttribute(name, "");
		else if (value !== false) element.setAttribute(name, value);
	}
	for (const child of children) if (child !== null && child !== undefined) element.append(child);
	return element;
}

const errorCode = (name: string) => "github.com/codemodify/comms-pbx/pbxapi." + name;

// message is an error as a person reads it: pbxd's answer without the API's name.
function message(error: unknown): string {
	if (error instanceof NotConnectedError) return "pbxd is not reachable";
	if (error instanceof RemoteError) return error.message.replace(/^.*?pbxapi\.[A-Za-z]+\.[A-Za-z]+: /, "");
	return String(error instanceof Error ? error.message : error);
}

function toast(text: string, kind: "info" | "success" | "failure" = "info"): void {
	const element = h("div", { class: "toast " + kind, role: kind === "failure" ? "alert" : "status" }, text);
	$("toasts").append(element);
	setTimeout(() => element.remove(), Math.min(4000 + text.length * 50, 20000));
}

// --- the connection ----------------------------------------------------------

// pbxd's clients, through pbx-wui: beside the page, same origin.
const clientsURL = (location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/clients";
let connection: Connection | undefined;
let auth: api.Auth;
let system: api.System;
let tenants: api.Tenants;
let users: api.Users;
let audit: api.Audit;
let config: api.Config;
let live: api.Live;
let calls: api.Calls;
let me: api.Me;
let tenant: api.Tenant | undefined; // the tenant shown

const tokenKey = () => "comms-pbx-token " + clientsURL;

async function boot(): Promise<void> {
	await open(localStorage.getItem(tokenKey()) ?? "");
}

// open connects with token ("" for none) and shows the PBX, or the sign-in form.
async function open(token: string): Promise<void> {
	connection?.close();
	try {
		connection = await connect({
			url: clientsURL, name: "web", version: "0.1.0", token, reconnect: true, signal: stopConnecting.signal,
			onConnected: () => status("connected"),
			onDisconnected: () => {
				if (ended) return;
				status("connection lost, connecting again…");
				void checkSession(); // pbx-wui's session ended, or pbxd away?
			},
			// pbxd's states (R13): what this client may see of each kind,
			// a version for each tenant; the page shown is fetched again
			// once for the states that move together
			states: api.configStates({
				[api.TenantsState]: changed, [api.UsersState]: changed, [api.ObjectsState]: changed,
				[api.RegistrationsState]: changed, [api.VoicemailState]: changed, [api.CallsState]: changed,
			}),
		});
	} catch (error) {
		if (token && error instanceof RefusedError) {
			localStorage.removeItem(tokenKey()); // the token is no longer good
			return open("");
		}
		if (ended) return;
		show(h("p", { class: "error" }, "pbxd is not reachable at " + clientsURL + ": " + message(error)));
		void checkSession();
		return;
	}
	auth = api.newAuth(connection);
	system = api.newSystem(connection);
	tenants = api.newTenants(connection);
	users = api.newUsers(connection);
	audit = api.newAudit(connection);
	config = api.newConfig(connection);
	live = api.newLive(connection);
	calls = api.newCalls(connection);
	try {
		me = await auth.Me();
	} catch (error) {
		if (error instanceof RemoteError && error.is(errorCode("ErrNotSignedIn"))) {
			signIn();
			return;
		}
		show(h("p", { class: "error" }, message(error)));
		return;
	}
	tenant = me.tenant ?? undefined;
	if (me.role === api.RoleProvider) {
		const all = await tenants.List();
		tenant = all?.[0];
		fillTenants(all ?? []);
	}
	start();
}

// --- pbx-wui's session -------------------------------------------------------
//
// pbx-wui's own sign-in, the launch link, is off by default (GET /sign-in
// says): then there is no session, and nothing ends the page. With it on,
// the page's session (the link's cookie) ends when pbx-wui restarts or on
// expiry, idle or lifetime (the page has no button ending it, the owner
// 2026-11-14): each time
// the WebSocket is lost the page asks for itself again, and a 401 or 403
// (or a redirect) means the session ended; the page then says so and
// stops reconnecting. pbxd's own Sign out is another matter.

let signInOn = false;
let ended = false;
const stopConnecting = new AbortController();

async function checkSession(): Promise<void> {
	if (ended || !signInOn) return;
	try {
		const answer = await fetch("/", { cache: "no-store", redirect: "manual", credentials: "same-origin" });
		if (answer.status === 401 || answer.status === 403 || answer.type === "opaqueredirect") sessionEnded();
	} catch {
		// pbx-wui itself is away: not known to have ended
	}
}

function sessionEnded(): void {
	if (ended || !signInOn) return;
	ended = true;
	stopConnecting.abort();
	connection?.close();
	$("main").replaceChildren();
	$("main").hidden = true;
	$("tabs").replaceChildren();
	$("who").textContent = "";
	$("tenant-box").hidden = true;
	$("signout").hidden = true;
	$("status").textContent = "";
	$("session-ended").hidden = false;
	document.title = "Session ended · comms-pbx";
}

// askSignIn asks pbx-wui whether its sign-in is on, so that the page's end
// is noticed only then; a 401 is a session already over.
async function askSignIn(): Promise<void> {
	try {
		const answer = await fetch("/sign-in", { cache: "no-store", redirect: "manual", credentials: "same-origin" });
		if (answer.status === 401 || answer.type === "opaqueredirect") {
			signInOn = true;
			sessionEnded();
			return;
		}
		if (!answer.ok) return;
		signInOn = ((await answer.json()) as { on: boolean }).on === true;
	} catch {
		// pbx-wui itself is away: sign-in taken as off
	}
}

function status(text: string): void {
	$("status").textContent = text;
}

function show(...content: Node[]): void {
	$("main").replaceChildren(...content);
}

function signIn(): void {
	$("tabs").replaceChildren();
	$("who").textContent = "";
	const login = h("input", { id: "login", autocomplete: "username", required: true, placeholder: "alice@acme, or admin" });
	const password = h("input", { id: "password", type: "password", autocomplete: "current-password", required: true });
	const error = h("p", { class: "error" });
	const form = h("form", { class: "card" },
		h("h1", {}, "Sign in"),
		h("p", { class: "muted" }, "comms-pbx at " + clientsURL),
		h("label", { for: "login" }, "Login"), login,
		h("label", { for: "password" }, "Password"), password,
		error,
		h("button", { type: "submit", class: "primary" }, "Sign in"));
	form.addEventListener("submit", async (event) => {
		event.preventDefault();
		error.textContent = "";
		try {
			const signed = await auth.SignIn({ login: login.value, password: password.value, client: "web: " + navigator.userAgent.slice(0, 150) });
			localStorage.setItem(tokenKey(), signed.token);
			await open(signed.token);
		} catch (e) {
			error.textContent = message(e);
		}
	});
	show(form);
	login.focus();
}

$("signout").addEventListener("click", async () => {
	try {
		await auth.SignOut();
	} catch {
		// signed out all the same
	}
	localStorage.removeItem(tokenKey());
	await open("");
});

// The page's theme: Light by default, Dark when picked in Settings, kept
// in this browser (the owner, 2026-11-18: Light and Dark only, pages light
// by default; settings per browser).
const themeKey = "comms-pbx-wui-theme";

function readTheme(): string {
	try {
		return localStorage.getItem(themeKey) === "dark" ? "dark" : "light";
	} catch {
		return "light";
	}
}

function useTheme(theme: string): void {
	document.documentElement.dataset.theme = theme;
	try {
		localStorage.setItem(themeKey, theme);
	} catch {
		// kept for this page alone
	}
}

document.documentElement.dataset.theme = readTheme();
$("settings").addEventListener("click", () => {
	const dialog = $<HTMLDialogElement>("settings-dialog");
	for (const input of dialog.querySelectorAll<HTMLInputElement>("input[name=theme]")) {
		input.checked = input.value === readTheme();
	}
	dialog.showModal();
});
$("settings-dialog").addEventListener("change", (event) => {
	const input = event.target as HTMLInputElement;
	if (input.name === "theme") {
		useTheme(input.value);
	}
});
$("settings-close").addEventListener("click", () => $<HTMLDialogElement>("settings-dialog").close());

function fillTenants(all: api.Tenant[]): void {
	const select = $<HTMLSelectElement>("tenant");
	select.replaceChildren(...all.map((t) => h("option", { value: t.id, selected: t.id === tenant?.id }, t.slug + " · " + t.name)));
	$("tenant-box").hidden = all.length === 0;
}

$("tenant").addEventListener("change", async () => {
	const all = (await tenants.List()) ?? [];
	tenant = all.find((t) => t.id === $<HTMLSelectElement>("tenant").value);
	showWho();
	refresh();
});

// --- the pages ----------------------------------------------------------------

interface Page {
	title: string;
	element: HTMLElement;
	refresh(): Promise<void>;
}

let pages: Page[] = [];
let shown = 0;

function start(): void {
	const staff = [api.RoleProvider, api.RoleAdmin, api.RoleOperator].includes(me.role);
	pages = [];
	if (staff) pages.push(objectsPage(), checkPage(), tracePage(), usersPage());
	if (staff || tenant) pages.push(callsPage(), voicemailPage(), phonesPage());
	if (staff) pages.push(trunksPage());
	if (me.role === api.RoleProvider || me.role === api.RoleAdmin) pages.push(auditPage());
	if (me.role === api.RoleProvider) pages.push(tenantsPage());
	if (!me.local) pages.push(mePage());
	$("signout").hidden = !!me.local;
	$("tabs").replaceChildren(...pages.map((page, index) => h("button", { type: "button", role: "tab", "aria-selected": index === 0 ? "true" : "false", click: () => select(index) }, page.title)));
	showWho();
	select(0);
	system.Info().then((info) => status(`connected · pbxd ${info.version}`)).catch(() => {});
}

function showWho(): void {
	let who = me.local ? "the local administrator" : me.user!.username + (me.tenant ? "@" + me.tenant.slug : "") + " (" + me.role + ")";
	if (!me.tenant && tenant) who += " · " + tenant.slug;
	$("who").textContent = who;
}

function select(index: number): void {
	shown = index;
	[...$("tabs").children].forEach((tab, i) => tab.setAttribute("aria-selected", i === index ? "true" : "false"));
	show(pages[index].element);
	refresh();
}

function refresh(): void {
	pages[shown]?.refresh().catch((error) => toast(message(error), "failure"));
}

// changed refreshes the page shown once for the states that moved
// together: at a connection every state comes at once.
let refreshing = false;
function changed(): void {
	if (refreshing) return;
	refreshing = true;
	setTimeout(() => {
		refreshing = false;
		refresh();
	}, 0);
}

// table is a table of rows; a row's click runs open when given.
function table<T>(columns: string[], rows: T[], cells: (row: T) => (string | Node)[], open?: (row: T) => void): HTMLTableElement {
	return h("table", {},
		h("thead", {}, h("tr", {}, ...columns.map((title) => h("th", {}, title)))),
		h("tbody", {}, ...rows.map((row) => {
			const tr = h("tr", open ? { class: "clickable", tabindex: "0" } : {}, ...cells(row).map((cell) => h("td", {}, cell)));
			if (open) {
				tr.addEventListener("click", () => open(row));
				tr.addEventListener("keydown", (event) => { if (event.key === "Enter") open(row); });
			}
			return tr;
		})));
}

// --- the dialog ---------------------------------------------------------------

interface DialogButton {
	label: string;
	kind?: "primary" | "danger";
	// run does the button's work; the dialog closes unless it returns false.
	run?: () => Promise<boolean | void> | boolean | void;
}

function dialog(title: string, body: Node, buttons: DialogButton[]): void {
	const element = $<HTMLDialogElement>("dialog");
	$("dialog-title").textContent = title;
	$("dialog-body").replaceChildren(body);
	const error = $("dialog-error");
	error.textContent = "";
	$("dialog-buttons").replaceChildren(...buttons.map((button) => {
		const b = h("button", { type: "button", class: button.kind ?? "" }, button.label);
		b.addEventListener("click", async () => {
			error.textContent = "";
			try {
				if ((await button.run?.()) !== false) element.close();
			} catch (e) {
				error.textContent = message(e);
			}
		});
		return b;
	}));
	element.showModal();
}

// confirmDelete asks before a delete, over any dialog open: Cancel is the
// default and has the focus (goframework R211, the owner 2026-11-20: every
// destructive question defaults to No), so Enter keeps what is there.
// true for Delete; Cancel, Escape and closing say no.
function confirmDelete(text: string): Promise<boolean> {
	const element = $<HTMLDialogElement>("confirm");
	$("confirm-text").textContent = text;
	// Answered by its buttons and by Escape (the dialog's cancel), each at
	// once: not on the dialog's close event, which comes later as a task of
	// its own, so a question asked again before it came was answered by the
	// first one's close (Cancel) and its Delete then did nothing.
	return new Promise((resolve) => {
		const finish = (answer: boolean) => {
			element.removeEventListener("cancel", escape);
			$("confirm-cancel").onclick = null;
			$("confirm-delete").onclick = null;
			if (element.open) element.close();
			resolve(answer);
		};
		const escape = (event: Event) => {
			event.preventDefault();
			finish(false);
		};
		element.addEventListener("cancel", escape);
		$("confirm-cancel").onclick = () => finish(false);
		$("confirm-delete").onclick = () => finish(true);
		element.showModal();
		$<HTMLButtonElement>("confirm-cancel").focus();
	});
}

function fields(...rows: [string, HTMLElement][]): HTMLFormElement {
	const form = h("form", { class: "fields" });
	for (const [label, field] of rows) {
		if (!field.id) field.id = "f-" + label.toLowerCase().replace(/\W+/g, "-");
		form.append(h("label", { for: field.id }, label), field);
	}
	return form;
}

// --- PBX: the objects -----------------------------------------------------------

const kindTitles: Record<string, string> = {
	extension: "Extensions", device: "Devices", ringgroup: "Ring groups", ivr: "IVRs", timecondition: "Time conditions",
	schedule: "Schedules", announcement: "Announcements", voicemail: "Voicemail", prompt: "Prompts", httplookup: "HTTP lookups",
	program: "Programs", trunk: "Trunks", did: "DIDs", inbound: "Inbound routes", outbound: "Outbound routes", cos: "Classes of service",
};
const kinds = api.Kinds;

const templates: Record<string, unknown> = {
	extension: { kind: api.KindExtension, name: "", number: "", extension: { voicemailId: "" } },
	device: { kind: api.KindDevice, name: "", device: { extensionId: "", type: api.DevicePhone, mac: "", location: "" } },
	ringgroup: { kind: api.KindRingGroup, name: "", number: "", ringgroup: { strategy: api.RingAll, members: [{ extensionId: "" }], onNoAnswer: { kind: api.KindVoicemail, id: "" } } },
	ivr: { kind: api.KindIVR, name: "", ivr: { greetingId: "", directDial: true, options: [{ digits: "1", destination: { kind: api.KindExtension, id: "" } }], onTimeout: { kind: api.DestHangup }, onInvalid: { kind: api.DestHangup } } },
	timecondition: { kind: api.KindTimeCondition, name: "", timecondition: { scheduleId: "", open: { kind: api.KindIVR, id: "" }, closed: { kind: api.KindVoicemail, id: "" } } },
	schedule: { kind: api.KindSchedule, name: "", schedule: { timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone, weekly: [{ days: ["mon", "tue", "wed", "thu", "fri"], from: "09:00", to: "17:00" }], closed: [] } },
	announcement: { kind: api.KindAnnouncement, name: "", announcement: { promptId: "", then: { kind: api.DestHangup } } },
	voicemail: { kind: api.KindVoicemail, name: "", voicemail: { pin: "", email: "", attach: true } },
	prompt: { kind: api.KindPrompt, name: "", prompt: { language: "en", text: "" } },
	httplookup: { kind: api.KindHTTPLookup, name: "", httplookup: { url: "https://", results: [], default: { kind: api.DestHangup }, onError: { kind: api.DestHangup } } },
	program: { kind: api.KindProgram, name: "", program: { program: "", onReturn: { kind: api.DestHangup }, onError: { kind: api.DestHangup } } },
	trunk: { kind: api.KindTrunk, name: "", trunk: { mode: api.TrunkRegister, host: "", transport: "udp", username: "", secret: "", numberFormat: api.NumberE164 } },
	did: { kind: api.KindDID, name: "", number: "+1", did: { trunkId: "" } },
	inbound: { kind: api.KindInbound, name: "", inbound: { didId: "", destination: { kind: api.KindTimeCondition, id: "" } } },
	outbound: { kind: api.KindOutbound, name: "", outbound: { order: 1, category: api.CategoryNational, trunkIds: [""], patterns: [{ prefix: "9", match: "NXXNXXXXXX", prepend: "+1" }] } },
	cos: { kind: api.KindClassOfServ, name: "", cos: { allowed: [api.CategoryLocal, api.CategoryNational, api.CategoryMobile] } },
};

function objectsPage(): Page {
	const editing = me.role === api.RoleProvider || me.role === api.RoleAdmin;
	let kind = api.KindExtension;
	let all: api.Object[] = [];
	const side = h("div", { class: "kinds" });
	const content = h("div");
	const element = h("div", { class: "split" }, side, content);

	const name = (id?: string) => {
		const o = all.find((x) => x.id === id);
		return o ? (o.number ? o.number + " " : "") + o.name : id ?? "";
	};
	const destination = (d?: api.Destination) =>
		!d?.kind ? "-" : d.kind === api.DestHangup ? "hang up" : d.kind === api.DestExternal ? "out to " + d.number : d.kind + " " + name(d.id);
	const details = (o: api.Object): string => {
		switch (o.kind) {
			case api.KindExtension: return [o.extension?.dnd ? "DND" : "", o.extension?.forwardAlways ? "forwarded to " + o.extension.forwardAlways : "", o.extension?.voicemailId ? "voicemail " + name(o.extension.voicemailId) : ""].filter(Boolean).join(", ");
			case api.KindDevice: return `${o.device?.type} of ${name(o.device?.extensionId)}, user ${o.device?.username}`;
			case api.KindTrunk: return `${o.trunk?.mode} ${o.trunk?.host}:${o.trunk?.port}/${o.trunk?.transport}`;
			case api.KindDID: return "through " + name(o.did?.trunkId);
			case api.KindInbound: return (o.inbound?.didId ? name(o.inbound.didId) : "any DID") + " → " + destination(o.inbound?.destination);
			case api.KindOutbound: return `${o.outbound?.order ?? 0}. ${o.outbound?.category}: ` + (o.outbound?.patterns ?? []).map((p) => (p.prefix ?? "") + "|" + p.match).join(" ");
			case api.KindClassOfServ: return (o.cos?.allowed ?? []).join(", ");
			case api.KindRingGroup: return `${o.ringgroup?.members?.length} members, ${o.ringgroup?.strategy}, then ${destination(o.ringgroup?.onNoAnswer)}`;
			case api.KindIVR: return `${o.ivr?.options?.length ?? 0} options, timeout → ${destination(o.ivr?.onTimeout)}`;
			case api.KindSchedule: return `${o.schedule?.timeZone}, ${o.schedule?.weekly?.length} hours, ${o.schedule?.closed?.length ?? 0} closed`;
			case api.KindTimeCondition: return "open → " + destination(o.timecondition?.open) + ", closed → " + destination(o.timecondition?.closed);
			case api.KindAnnouncement: return name(o.announcement?.promptId) + " → " + destination(o.announcement?.then);
			case api.KindVoicemail: return o.voicemail?.email ?? "";
			case api.KindPrompt: return o.prompt?.text ?? "";
			case api.KindHTTPLookup: return o.httplookup?.url ?? "";
			case api.KindProgram: return o.program?.program ?? "";
		}
		return "";
	};

	const render = () => {
		const counts = new Map<string, number>();
		for (const o of all) counts.set(o.kind, (counts.get(o.kind) ?? 0) + 1);
		side.replaceChildren(...kinds.map((k) => h("button", { type: "button", "aria-current": k === kind ? "true" : "false", click: () => { kind = k; render(); } },
			h("span", {}, kindTitles[k]), h("span", { class: "muted" }, String(counts.get(k) ?? 0)))));
		const shown = all.filter((o) => o.kind === kind).sort((a, b) => (a.number ?? "").length - (b.number ?? "").length || (a.number ?? "").localeCompare(b.number ?? ""));
		content.replaceChildren(
			h("div", { class: "toolbar" }, h("h2", {}, kindTitles[kind]),
				editing ? h("button", { type: "button", class: "primary", click: () => editor(templates[kind], "New " + kindTitles[kind].replace(/s$/, "").toLowerCase()) }, "New") : null),
			shown.length === 0 ? h("p", { class: "muted" }, "None yet.") :
				table(["Number", "Name", "Details", "ID"], shown,
					(o) => [o.number ?? "", o.name + (o.disabled ? " (disabled)" : ""), details(o), h("span", { class: "id" }, o.id ?? "")],
					(o) => editor(o, o.kind + " " + o.name, o)));
	};

	const editor = (value: unknown, title: string, existing?: api.Object) => {
		const area = h("textarea", { spellcheck: "false", "aria-label": "The object as JSON" });
		area.value = JSON.stringify(value, null, 2);
		const buttons: DialogButton[] = [];
		if (existing && editing) {
			buttons.push({ label: "Delete", kind: "danger", run: async () => {
				if (!(await confirmDelete(`Delete ${existing.kind} "${existing.name}"?`))) return false;
				try {
					await config.Delete(existing.id!);
				} catch (error) {
					if (error instanceof RemoteError && error.is(errorCode("ErrInUse"))) {
						const users = (await config.UsedBy(existing.id!)) ?? [];
						throw new Error("In use by: " + users.map((u) => u.kind + " " + u.name).join(", "));
					}
					throw error;
				}
				toast("Deleted " + existing.name, "success");
			} });
		}
		if (existing) {
			buttons.push({ label: "Used by", run: async () => {
				const users = (await config.UsedBy(existing.id!)) ?? [];
				toast(users.length ? "Used by: " + users.map((u) => u.kind + " " + u.name).join(", ") : "Nothing points at it.");
				return false;
			} });
		}
		buttons.push({ label: editing ? "Cancel" : "Close" });
		if (editing) {
			buttons.push({ label: "Save", kind: "primary", run: async () => {
				let object: api.Object;
				try {
					object = JSON.parse(area.value);
				} catch (error) {
					throw new Error("JSON: " + message(error));
				}
				object.tenantId ||= tenant?.id ?? "";
				const kept = await config.Put(object);
				toast("Saved " + kept.kind + " " + kept.name, "success");
			} });
		}
		dialog(title, area, buttons);
		area.focus();
	};

	return {
		title: "PBX", element, refresh: async () => {
			if (!tenant) { content.replaceChildren(h("p", { class: "muted" }, "No tenant yet: add one in Tenants.")); return; }
			all = (await config.List({ tenantId: tenant.id })) ?? [];
			render();
		},
	};
}

// --- Check and Trace --------------------------------------------------------------

function checkPage(): Page {
	const element = h("div");
	return {
		title: "Check", element, refresh: async () => {
			if (!tenant) return;
			const problems = (await config.Check(tenant.id)) ?? [];
			element.replaceChildren(h("div", { class: "toolbar" }, h("h2", {}, problems.length ? `${problems.length} problem(s)` : "No problems")),
				problems.length ? table(["", "Problem"], problems, (p) => [h("span", { class: "sev-" + p.severity }, p.severity), p.message]) :
					h("p", { class: "muted" }, "Every call has somewhere to go."));
		},
	};
}

function tracePage(): Page {
	const to = h("input", { required: true, placeholder: "+12125550100, or a number an extension dials" });
	const from = h("input", { placeholder: "the caller's number" });
	const extension = h("input", { placeholder: "the calling extension's number, for a call from inside" });
	const at = h("input", { type: "datetime-local" });
	const digits = h("input", { placeholder: "what the caller presses at menus: 1,201" });
	const answer = h("input", { type: "checkbox" });
	const result = h("div");
	const form = fields(["To", to], ["From", from], ["Extension", extension], ["At", at], ["Presses", digits], ["Phones answer", answer]);
	form.append(h("div", { class: "actions" }, h("button", { type: "submit", class: "primary" }, "Trace")));
	form.addEventListener("submit", async (event) => {
		event.preventDefault();
		try {
			const input: api.TraceInput = { tenantId: tenant?.id ?? "", to: to.value.trim(), from: from.value.trim(), answer: answer.checked };
			if (at.value) input.at = new Date(at.value).toISOString();
			if (digits.value.trim()) input.digits = digits.value.split(",").map((d) => d.trim());
			if (extension.value.trim()) {
				const found = ((await config.List({ tenantId: input.tenantId, kind: api.KindExtension })) ?? []).find((o) => o.number === extension.value.trim());
				if (!found) throw new Error("No extension " + extension.value.trim());
				input.extensionId = found.id;
			}
			const trace = await config.Trace(input);
			result.replaceChildren(h("h2", {}, "→ " + trace.end),
				table(["", "Where", "", "What happens"], (trace.steps ?? []).map((step, i) => ({ step, i })), ({ step, i }) => [String(i + 1), step.kind, step.name ?? "", step.detail]));
			result.querySelector("table")?.classList.add("trace");
		} catch (error) {
			toast(message(error), "failure");
		}
	});
	const element = h("div", {}, h("div", { class: "toolbar" }, h("h2", {}, "What would a call do?")), form, result);
	return { title: "Trace", element, refresh: async () => {} };
}

// --- Users, Audit, Tenants ------------------------------------------------------------

function usersPage(): Page {
	const element = h("div");
	const managing = me.role === api.RoleProvider || me.role === api.RoleAdmin;
	const roles = () => (tenant ? [api.RoleUser, api.RoleOperator, api.RoleAdmin] : [api.RoleProvider]);
	const select = (options: string[], value: string) => h("select", {}, ...options.map((o) => h("option", { value: o, selected: o === value }, o)));

	const create = () => {
		const username = h("input", { required: true }), name = h("input"), email = h("input", { type: "email" });
		const role = select(roles(), roles()[0]), password = h("input", { type: "password", placeholder: "10 characters at least" });
		dialog("New user", fields(["User name", username], ["Name", name], ["E-mail", email], ["Role", role], ["Password", password]), [
			{ label: "Cancel" },
			{ label: "Add", kind: "primary", run: async () => {
				await users.Create({ tenantId: tenant?.id, username: username.value, displayName: name.value, email: email.value, role: role.value, password: password.value });
			} },
		]);
	};
	const edit = (user: api.User) => {
		const name = h("input"), email = h("input", { type: "email" }), role = select(roles(), user.role), disabled = h("input", { type: "checkbox" });
		name.value = user.displayName ?? "";
		email.value = user.email ?? "";
		disabled.checked = !!user.disabled;
		const password = h("input", { type: "password", placeholder: "leave empty to keep it" });
		dialog("User " + user.username, fields(["Name", name], ["E-mail", email], ["Role", role], ["Disabled", disabled], ["New password", password]), [
			{ label: "Delete", kind: "danger", run: async () => {
				if (!(await confirmDelete("Delete user " + user.username + "?"))) return false;
				await users.Delete(user.id);
			} },
			{ label: "Cancel" },
			{ label: "Save", kind: "primary", run: async () => {
				await users.Update({ ...user, displayName: name.value, email: email.value, role: role.value, disabled: disabled.checked });
				if (password.value) await users.SetPassword({ userId: user.id, password: password.value });
			} },
		]);
	};
	return {
		title: "Users", element, refresh: async () => {
			const list = (await users.List(tenant?.id ?? "")) ?? [];
			element.replaceChildren(
				h("div", { class: "toolbar" }, h("h2", {}, tenant ? "Users of " + tenant.slug : "Providers"),
					managing ? h("button", { type: "button", class: "primary", click: create }, "New") : null),
				table(["User", "Role", "Name", "E-mail", ""], list, (u) => [u.username, u.role, u.displayName ?? "", u.email ?? "", u.disabled ? "disabled" : ""],
					managing ? edit : undefined));
		},
	};
}

function auditPage(): Page {
	const element = h("div");
	return {
		title: "Audit", element, refresh: async () => {
			const entries = (await audit.List({ tenantId: me.role === api.RoleProvider ? "" : tenant?.id, limit: 500 })) ?? [];
			element.replaceChildren(h("div", { class: "toolbar" }, h("h2", {}, "Audit")),
				table(["When", "Who", "Did", "To", ""], entries, (e) => [new Date(e.at).toLocaleString(), e.actor, e.action, e.object, e.detail ?? ""]));
		},
	};
}

// blocks are numbers with their runs folded into blocks, as Tenants.Assign
// takes them: "+12125550100..199".
function blocks(numbers: string[]): string[] {
	const sorted = [...numbers].sort((a, b) => a.length - b.length || (a < b ? -1 : a > b ? 1 : 0));
	const value = (n: string) => BigInt(n.replace(/^\+/, ""));
	const out: string[] = [];
	for (let i = 0; i < sorted.length;) {
		let j = i;
		while (j + 1 < sorted.length && sorted[j + 1].length === sorted[j].length && /^\+?\d+$/.test(sorted[j]) && /^\+?\d+$/.test(sorted[j + 1]) && value(sorted[j + 1]) === value(sorted[j]) + 1n) j++;
		if (j === i) out.push(sorted[i]);
		else {
			const first = sorted[i], last = sorted[j];
			let prefix = 0;
			while (first[prefix] === last[prefix]) prefix++;
			out.push(first + ".." + last.slice(prefix));
		}
		i = j + 1;
	}
	return out;
}

// assigned says what is assigned to a tenant: "+12125550100..109 (10 DIDs);
// 0004f2aabbcc (1 MAC)", the first few blocks of each.
function assigned(all: api.Assignment[], tenantId: string): string {
	const parts: string[] = [];
	for (const kind of [api.AssignDID, api.AssignMAC]) {
		const keys = all.filter((a) => a.tenantId === tenantId && a.kind === kind).map((a) => a.key);
		if (keys.length === 0) continue;
		const shown = kind === api.AssignDID ? blocks(keys) : keys;
		const what = kind.toUpperCase() + (keys.length === 1 ? "" : "s");
		parts.push(shown.slice(0, 4).join(", ") + (shown.length > 4 ? ", …" : "") + ` (${keys.length} ${what})`);
	}
	return parts.join("; ") || "none";
}

function tenantsPage(): Page {
	const element = h("div");
	let assignments: api.Assignment[] = [];
	// assign hands a tenant DIDs and desk phones' MACs, or takes them back:
	// what its admins may route and provision
	const assign = (t: api.Tenant) => {
		const dids = h("input", { placeholder: "+12125550100..199, +13105550000" }), macs = h("input", { placeholder: "the desk phones shipped to it: 0004f2aabbcc" });
		const undids = h("input", { placeholder: "each let go of first: no DID or phone on it" }), unmacs = h("input");
		const keys = (input: HTMLInputElement) => input.value.split(",").map((k) => k.trim()).filter((k) => k !== "");
		dialog("Numbers and phones of " + t.slug, fields(["Assigned", h("p", {}, assigned(assignments, t.id))], ["Assign DIDs", dids], ["Assign MACs", macs],
			["Take back DIDs", undids], ["Take back MACs", unmacs]), [
			{ label: "Cancel" },
			{ label: "Save", kind: "primary", run: async () => {
				if (keys(undids).length) await tenants.Unassign({ kind: api.AssignDID, keys: keys(undids) });
				if (keys(unmacs).length) await tenants.Unassign({ kind: api.AssignMAC, keys: keys(unmacs) });
				if (keys(dids).length) await tenants.Assign({ tenantId: t.id, kind: api.AssignDID, keys: keys(dids) });
				if (keys(macs).length) await tenants.Assign({ tenantId: t.id, kind: api.AssignMAC, keys: keys(macs) });
			} },
		]);
	};
	const create = () => {
		const slug = h("input", { required: true, placeholder: "acme: in logins (alice@acme) and SIP domains" }), name = h("input", { required: true });
		dialog("New tenant", fields(["Slug", slug], ["Name", name]), [
			{ label: "Cancel" },
			{ label: "Add", kind: "primary", run: async () => {
				const made = await tenants.Create({ slug: slug.value, name: name.value });
				tenant ??= made;
				fillTenants((await tenants.List()) ?? []);
				showWho();
			} },
		]);
	};
	const edit = (t: api.Tenant) => {
		const name = h("input"), disabled = h("input", { type: "checkbox" });
		name.value = t.name;
		disabled.checked = !!t.disabled;
		dialog("Tenant " + t.slug, fields(["Name", name], ["Disabled", disabled]), [
			{ label: "Delete", kind: "danger", run: async () => {
				if (prompt(`Delete tenant ${t.slug} and everything it owns? Type its slug to confirm.`) !== t.slug) return false;
				await tenants.Delete(t.id);
				const all = (await tenants.List()) ?? [];
				if (tenant?.id === t.id) tenant = all[0];
				fillTenants(all);
				showWho();
			} },
			// the one dialog shows the numbers instead: closed first, left open after
			{ label: "Numbers and phones", run: async () => { $<HTMLDialogElement>("dialog").close(); assign(t); return false; } },
			{ label: "Cancel" },
			{ label: "Save", kind: "primary", run: async () => { await tenants.Update({ ...t, name: name.value, disabled: disabled.checked }); } },
		]);
	};
	return {
		title: "Tenants", element, refresh: async () => {
			const list = (await tenants.List()) ?? [];
			assignments = (await tenants.Assignments("")) ?? [];
			element.replaceChildren(h("div", { class: "toolbar" }, h("h2", {}, "Tenants"), h("button", { type: "button", class: "primary", click: create }, "New")),
				table(["Slug", "Name", "Numbers and phones", "Created", ""], list,
					(t) => [t.slug, t.name, assigned(assignments, t.id), new Date(t.created).toLocaleDateString(), t.disabled ? "disabled" : ""], edit));
		},
	};
}

// --- Calls and Phones ------------------------------------------------------------------

function callsPage(): Page {
	const element = h("div");
	const talked = (c: api.CallRecord) => c.answered && c.ended ? Math.round((Date.parse(c.ended) - Date.parse(c.answered)) / 1000) + " s" : "";
	const open = async (c: api.CallRecord) => {
		const call = await calls.Get(c.id);
		dialog(call.from + " → " + call.to, table(["At", "Where", "", "What happens"], call.events ?? [],
			(e) => [new Date(e.at).toLocaleTimeString(), e.kind, e.name ?? "", e.detail]), [{ label: "Close" }]);
	};
	return {
		title: "Calls", element, refresh: async () => {
			if (!tenant) return;
			const list = (await calls.List({ tenantId: tenant.id, limit: 500 })) ?? [];
			element.replaceChildren(h("div", { class: "toolbar" }, h("h2", {}, "Calls")),
				list.length === 0 ? h("p", { class: "muted" }, "No calls yet.") :
					table(["When", "", "From → To", "Ended", "Talked", ""], list,
						(c) => [new Date(c.started).toLocaleString(), c.direction, c.from + " → " + c.to, c.end, talked(c), c.detail ?? ""],
						(c) => { open(c).catch((error) => toast(message(error), "failure")); }));
		},
	};
}

// reach is a registration's status: internal/link's Reach.
function reach(r: api.Registration): string {
	switch (r.status) {
		case api.StatusReachable: return (r.roundTripMs ?? 0) < 1 ? "<1 ms" : Math.round(r.roundTripMs ?? 0) + " ms";
		case api.StatusUnreachable: return "no answer";
	}
	return "";
}

// voicemailPage is the messages the caller may see: staff every box of
// the tenant, users their own; played here, from pbxd's WAV.
function voicemailPage(): Page {
	const element = h("div");
	const player = h("audio", { controls: "" }) as HTMLAudioElement;
	player.hidden = true;
	let playing = "";
	const play = async (m: api.Message) => {
		const wav = await calls.Recording({ tenantId: tenant!.id, boxId: m.boxId, id: m.id });
		const bytes = Uint8Array.from(atob(wav ?? ""), (c) => c.charCodeAt(0));
		if (playing) URL.revokeObjectURL(playing);
		playing = URL.createObjectURL(new Blob([bytes], { type: "audio/wav" }));
		player.src = playing;
		player.hidden = false;
		// a browser refusing to start it unasked leaves its play button
		await player.play().catch(() => {});
	};
	const remove = async (m: api.Message) => {
		if (!(await confirmDelete(`Delete the message from ${m.from} of ${new Date(m.at).toLocaleString()}?`))) return;
		await calls.DeleteMessage({ tenantId: tenant!.id, boxId: m.boxId, id: m.id });
	};
	const button = (label: string, run: () => Promise<void>) => h("button", { type: "button", click: (event: Event) => {
		event.stopPropagation();
		run().catch((error) => toast(message(error), "failure"));
	} }, label);
	return {
		title: "Voicemail", element, refresh: async () => {
			if (!tenant) return;
			const [list, boxes] = await Promise.all([calls.Messages({ tenantId: tenant.id }), config.List({ tenantId: tenant.id, kind: api.KindVoicemail }).catch(() => [])]);
			const names = new Map((boxes ?? []).map((b) => [b.id ?? "", b.name]));
			const messages = list ?? [];
			const fresh = messages.filter((m) => m.new).length;
			element.replaceChildren(h("div", { class: "toolbar" }, h("h2", {}, fresh ? `Voicemail: ${fresh} new` : "Voicemail")), player,
				messages.length === 0 ? h("p", { class: "muted" }, "No messages.") :
					table(["Box", "From", "When", "Length", "", ""], messages,
						(m) => [names.get(m.boxId) ?? m.boxId, m.from, new Date(m.at).toLocaleString(), length(m.seconds), m.new ? "new" : "",
							h("span", {}, button("Play", () => play(m)), " ", button("Delete", () => remove(m)))]));
		},
	};
}

// length is a message's length: internal/link's Length.
function length(seconds: number): string {
	return Math.floor(seconds / 60) + ":" + String(seconds % 60).padStart(2, "0");
}

// trunksPage is how the tenant's trunks stand.
function trunksPage(): Page {
	const element = h("div");
	return {
		title: "Trunks", element, refresh: async () => {
			if (!tenant) return;
			const [list, trunks] = await Promise.all([live.Trunks(tenant.id), config.List({ tenantId: tenant.id, kind: api.KindTrunk })]);
			const names = new Map((trunks ?? []).map((t) => [t.id ?? "", t.name]));
			element.replaceChildren(h("div", { class: "toolbar" }, h("h2", {}, "Trunks")),
				(list ?? []).length === 0 ? h("p", { class: "muted" }, "No trunk is enabled.") :
					table(["Trunk", "State", "", "From"], list ?? [],
						(s) => [names.get(s.trunkId) ?? s.trunkId, s.state, s.detail ?? "", (s.addresses ?? []).join(", ")]));
		},
	};
}

function phonesPage(): Page {
	const element = h("div");
	return {
		title: "Phones", element, refresh: async () => {
			if (!tenant) return;
			const [list, devices] = await Promise.all([live.Registrations(tenant.id), config.List({ tenantId: tenant.id, kind: api.KindDevice })]);
			const names = new Map((devices ?? []).map((d) => [d.id ?? "", d.name]));
			element.replaceChildren(h("div", { class: "toolbar" }, h("h2", {}, "Phones")),
				(list ?? []).length === 0 ? h("p", { class: "muted" }, "No phone is registered.") :
					table(["Device", "From", "", "Phone", "Answers", "Until"], list ?? [],
						(r) => [names.get(r.deviceId) ?? r.deviceId, r.source, r.transport, r.userAgent ?? "", reach(r), new Date(r.expires).toLocaleTimeString()]));
		},
	};
}

// --- Me -----------------------------------------------------------------------------

function mePage(): Page {
	const element = h("div");
	return {
		title: "Me", element, refresh: async () => {
			const mine = (await config.List({ tenantId: tenant?.id ?? "" })) ?? [];
			const extension = mine.find((o) => o.kind === api.KindExtension && o.extension?.userId === me.user?.id);
			const voicemail = mine.find((o) => o.id === extension?.extension?.voicemailId);
			const password = h("button", { type: "button", click: changePassword }, "Change password…");
			if (!extension) {
				element.replaceChildren(h("h2", {}, link()), h("p", { class: "muted" }, "You have no extension yet."), password);
				return;
			}
			const e = extension.extension!;
			const dnd = h("input", { type: "checkbox" }), always = h("input"), busy = h("input"), noAnswer = h("input");
			const pin = h("input", { inputmode: "numeric", placeholder: "4 to 10 digits" });
			dnd.checked = !!e.dnd;
			always.value = e.forwardAlways ?? "";
			busy.value = e.forwardBusy ?? "";
			noAnswer.value = e.forwardNoAnswer ?? "";
			pin.value = voicemail?.voicemail?.pin ?? "";
			const rows: [string, HTMLElement][] = [["Do not disturb", dnd], ["Forward all calls to", always], ["Forward when busy", busy], ["Forward unanswered", noAnswer]];
			if (voicemail) rows.push(["Voicemail PIN", pin]);
			const form = fields(...rows);
			form.append(h("div", { class: "actions" }, h("button", { type: "submit", class: "primary" }, "Save"), password));
			form.addEventListener("submit", async (event) => {
				event.preventDefault();
				try {
					await config.Put({ ...extension, extension: { ...e, dnd: dnd.checked, forwardAlways: always.value.trim(), forwardBusy: busy.value.trim(), forwardNoAnswer: noAnswer.value.trim() } });
					if (voicemail && pin.value !== (voicemail.voicemail?.pin ?? "")) await config.Put({ ...voicemail, voicemail: { ...voicemail.voicemail!, pin: pin.value } });
					toast("Saved", "success");
				} catch (error) {
					toast(message(error), "failure");
				}
			});
			element.replaceChildren(h("h2", {}, "Extension " + extension.number + " · " + extension.name), form);
		},
	};
	function link(): string {
		return me.user ? me.user.displayName || me.user.username : "";
	}
	function changePassword(): void {
		const old = h("input", { type: "password", autocomplete: "current-password" }), fresh = h("input", { type: "password", autocomplete: "new-password", placeholder: "10 characters at least" });
		dialog("Change password", fields(["Current password", old], ["New password", fresh]), [
			{ label: "Cancel" },
			{ label: "Change", kind: "primary", run: async () => { await auth.ChangePassword({ old: old.value, new: fresh.value }); toast("Password changed; your other sessions ended", "success"); } },
		]);
	}
}

void askSignIn();
boot();
