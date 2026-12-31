// mh's extension for a coordinator in pi. mh writes this file at each launch, so changes to it are lost.
// It reports pi's events to `mh hook` and does what mh answers: the decisions are mh's, not this file's.
import { type ChildProcess, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { Text, wrapTextWithAnsi } from "@earendil-works/pi-tui";
import { Type } from "typebox";

const HOOK_TIMEOUT = 10_000;
const STOP_TIMEOUT = 30_000;
const ROLE_TIMEOUT = 60_000;
const DELIVERY_INTERVAL = 500;
const INPUT_GRACE = 2_000;
const MAX_OUTPUT = 30_000; // characters of a run's output, from its end
const DIALOG_ROWS = 17; // of the terminal that pi needs besides the reason and the command in the gate's dialog
const PART_ROWS = 3; // that a command in parts needs besides

interface Answer {
	context?: string;
	block?: string;
	ask?: string;
	failed?: string; // why there's no answer from mh
}

interface Run {
	id: string;
	args: string[];
	session: string; // that started it, and gets its result
	child: ChildProcess;
	output: string;
	cut: boolean;
	code?: number | null; // set once it has ended; null after a signal
}

// pi sets up extensions anew on /reload, /new, /resume and /fork, but runs go on.
interface Registry {
	runs: Map<string, Run>;
	ended?: () => void; // of the instance that's active
}
const registry: Registry = ((globalThis as any)[Symbol.for("mh.pi.runs")] ??= { runs: new Map() });

function hook(event: string, payload: object, cwd: string): Promise<Answer> {
	return new Promise((resolve) => {
		const child = spawn("mh", ["hook", event, "pi"], { cwd, stdio: ["pipe", "pipe", "ignore"] });
		const timer = setTimeout(
			() => {
				child.kill("SIGKILL");
				resolve({ failed: "mh took too long" });
			},
			event === "stop" ? STOP_TIMEOUT : HOOK_TIMEOUT,
		);
		const finish = (answer: Answer) => {
			clearTimeout(timer);
			resolve(answer);
		};
		let output = "";
		child.stdout.setEncoding("utf8").on("data", (data: string) => {
			output += data;
		});
		child.on("error", (error) => finish({ failed: error.message }));
		child.on("close", (code) => finish(code === 0 ? parseAnswer(output) : { failed: `mh hook ended with exit code ${code}` }));
		child.stdin.on("error", () => {}); // unhandled, it would crash pi
		child.stdin.end(JSON.stringify(payload));
	});
}

function parseAnswer(output: string): Answer {
	if (output.trim() === "") return {};
	try {
		const answer = JSON.parse(output);
		if (answer && typeof answer === "object" && !Array.isArray(answer)) return answer;
	} catch {}
	return { failed: "mh hook's answer can't be read" };
}

function quote(args: string[]): string {
	return args.map((arg) => (/^[\w@%+=:,./-]+$/.test(arg) ? arg : `'${arg.replaceAll("'", "'\\''")}'`)).join(" ");
}

// Splits a command into parts that fit on the screen, since pi cuts off the end of a taller dialog, choices included.
function commandParts(command: string, reason: string): string[] {
	const wrap = (text: string) => wrapTextWithAnsi(text, Math.max(20, (process.stdout.columns ?? 80) - 2));
	const clean = command.replaceAll("\t", "   ").replace(/[\x00-\x09\x0b-\x1f\x7f-\x9f]/g, "\ufffd"); // it can't control the terminal
	const lines = wrap(clean);
	const room = (process.stdout.rows ?? 24) - DIALOG_ROWS - wrap(reason).length;
	if (lines.length <= room) return [lines.join("\n")];
	const size = Math.max(3, room - PART_ROWS);
	const parts: string[] = [];
	for (let i = 0; i < lines.length; i += size) parts.push(lines.slice(i, i + size).join("\n"));
	return parts;
}

// Only offers Yes once the whole command has been shown.
async function approves(ctx: ExtensionContext, reason: string, command: string): Promise<boolean> {
	const parts = commandParts(command, reason);
	for (let i = 0; ; i = (i + 1) % parts.length) {
		const last = i === parts.length - 1;
		const choices = last ? ["No", "Yes"] : ["No"];
		let title = `${reason}\n\n${parts[i]}`;
		if (parts.length > 1) {
			title += `\n\nThis is only part ${i + 1} of ${parts.length} of the command.${last ? "" : " You can say yes after the last one."}`;
			choices.push(`Show part ${last ? 1 : i + 2}`);
		}
		// With the signal, an open dialog doesn't hold up pi's exit.
		const choice = await ctx.ui.select(title, choices, { signal: ctx.signal, blockedKind: "permission" });
		if (!choice?.startsWith("Show")) return choice === "Yes";
	}
}

function runMessage(run: Run) {
	let output = run.output.trim();
	if (run.cut) output = `(The start of the output was cut.)\n${output.slice(output.indexOf("\n") + 1)}`;
	const status = run.code === null ? "was ended by a signal" : `ended with exit status ${run.code}`;
	return {
		customType: "mh-agent-run",
		content: `From mh, not from the user: \`mh agent run ${quote(run.args)}\` ${status}.\n\n${output || "(no output)"}`,
		display: true,
		details: { id: run.id, args: run.args, code: run.code },
	};
}

export default function (pi: ExtensionAPI) {
	let calls: Promise<unknown> = Promise.resolve();
	let continued = false;
	let dialogs = 0;
	let lastInput = 0;
	let delivery: NodeJS.Timeout | undefined;
	let closed = false;

	// Calls reach mh one at a time, in order. The result never rejects.
	function call(event: string, ctx: ExtensionContext, fields: object = {}): Promise<Answer> {
		const { cwd, sessionManager } = ctx;
		const payload = {
			session_id: sessionManager.getSessionId(),
			transcript_path: sessionManager.getSessionFile(),
			cwd,
			...fields,
		};
		const answer = calls.then(() => hook(event, payload, cwd)).catch((error): Answer => ({ failed: String(error) }));
		calls = answer;
		return answer;
	}

	const contextMessage = (content: string) => ({ customType: "mh-context", content, display: true });

	pi.on("session_start", async (event, ctx) => {
		const session = ctx.sessionManager.getSessionId();
		const { context } = await call("session-start", ctx, { source: event.reason });
		if (closed) return;
		if (context) pi.sendMessage(contextMessage(context), { triggerTurn: false });
		// Only now, so that a run that ended can't start a turn without the context.
		registry.ended = () => {
			delivery ??= setInterval(() => deliver(ctx, session), DELIVERY_INTERVAL);
		};
		registry.ended();
	});

	pi.on("session_compact", async (event, ctx) => {
		const { context } = await call("session-start", ctx, { source: "compact" });
		if (!context) return;
		// Only a steered message reaches the next request of a run that goes on, but after a final reply it would start a turn.
		const goesOn = event.willRetry || ctx.signal !== undefined;
		pi.sendMessage(contextMessage(context), goesOn ? { deliverAs: "steer" } : { triggerTurn: false });
	});

	pi.on("session_shutdown", async (event, ctx) => {
		closed = true;
		clearInterval(delivery);
		registry.ended = undefined;
		if (event.reason === "quit") {
			for (const run of registry.runs.values()) run.child.kill("SIGTERM");
		}
		await call("session-end", ctx, { reason: event.reason });
	});

	pi.on("before_agent_start", async (_event, ctx) => {
		const { context } = await call("prompt-submit", ctx);
		if (context) return { message: contextMessage(context) };
	});

	pi.on("input", () => {
		lastInput = Date.now();
	});

	// pi can go on after the end of a turn without before_agent_start.
	pi.on("agent_start", (_event, ctx) => {
		void call("post-tool", ctx);
	});

	pi.on("agent_before_settle", async (event, ctx) => {
		const { block } = await call("stop", ctx, { outcome: event.outcome, continued });
		if (!block) return;
		continued = true;
		// Without the entry, pi has nothing to continue with.
		return {
			entries: [...event.entries, { type: "custom_message", customType: "mh-stop", content: block, display: true }],
			continue: true,
		};
	});

	pi.on("agent_settled", async (event, ctx) => {
		continued = false;
		if (event.aborted) await call("turn-aborted", ctx);
	});

	// Also raised for each bash call in a codemode script.
	pi.on("tool_call", async (event, ctx) => {
		if (event.toolName !== "bash") return;
		const command: unknown = event.input.command;
		const answer = typeof command === "string" ? await call("pre-tool", ctx, { command }) : { failed: "it isn't text" };
		const reason = answer.failed ? `mh asks the user, since it couldn't check this command: ${answer.failed}.` : answer.ask;
		if (!reason) return;
		if (!ctx.hasUI) return { block: true, reason: `${reason} There's nobody to ask here, so it wasn't run.` };

		dialogs++;
		void call("notification", ctx, { tool: "bash", message: reason });
		try {
			if (await approves(ctx, reason, typeof command === "string" ? command : String(JSON.stringify(command)))) return;
		} finally {
			if (--dialogs === 0) void call("post-tool", ctx);
		}
		return { block: true, reason: `The user declined this command. Don't retry it or work around it. ${reason}` };
	});

	for (const [name, role, description] of [
		["mh-new-task", "coordinator", "Start or resume the mh coordinator for the current task"],
		["mh-task-summary", "task-summary", "Summarize an mh task, by default the current one"],
		["mh-find-task-repos", "find-task-repos", "Find which repos an issue touches before creating an mh task"],
		["mh-cleanup-branches", "cleanup-branches", "Explain leftover branches and delete the ones you name"],
	]) {
		pi.registerCommand(name, {
			description,
			handler: async (args, ctx) => {
				if (!ctx.isIdle()) ctx.ui.notify(`/${name} runs once pi is idle`);
				await ctx.waitForIdle();
				await calls; // mh gives the role only to a session that it knows
				const result = await pi.exec("mh", ["role", role], { timeout: ROLE_TIMEOUT });
				const errors = result.stderr.trim();
				if (result.code !== 0) {
					const why = result.killed ? "it took too long" : errors || `exit status ${result.code}`;
					ctx.ui.notify(`mh role ${role} failed: ${why}`, "error");
					return;
				}
				if (errors) ctx.ui.notify(errors, "warning");
				await ctx.waitForIdle(); // a message during /compact would start a run next to it
				pi.sendMessage(
					{
						customType: "mh-role",
						content: `${result.stdout.trimEnd()}\n\n## Arguments\n${args}\n`,
						display: true,
						details: { command: name, args },
					},
					{ triggerTurn: true },
				);
			},
		});
	}

	pi.registerTool({
		name: "mh_agent_run",
		label: "mh agent run",
		description:
			"Start `mh agent run` in the background, in the current folder. It returns at once. " +
			"When the run ends, a message with its output and exit status arrives, at the end of your turn at the earliest.",
		promptSnippet: "Start `mh agent run` in the background; a message arrives when it ends",
		exposure: "model-only",
		parameters: Type.Object({
			args: Type.Array(Type.String(), {
				description: 'What follows `mh agent run`, one word per item, such as ["explorer", "--brief", "notes/a-brief.md", "--out", "notes/a-report.md"]',
			}),
		}),
		// Not tied to the turn's signal: Esc doesn't end a run.
		async execute(_toolCallId, { args }, _signal, _onUpdate, ctx) {
			const session = ctx.sessionManager.getSessionId();
			const child = spawn("mh", ["agent", "run", ...args], { cwd: ctx.cwd, stdio: ["ignore", "pipe", "pipe"] });
			const run: Run = { id: randomUUID(), args, session, child, output: "", cut: false };
			for (const stream of [child.stdout, child.stderr]) {
				stream.setEncoding("utf8").on("data", (data: string) => {
					run.output += data;
					if (run.output.length > MAX_OUTPUT) {
						run.output = run.output.slice(-MAX_OUTPUT);
						run.cut = true;
					}
				});
			}
			child.on("close", (code) => {
				run.code = code;
				registry.ended?.();
			});
			await once(child, "spawn"); // rejects if it can't start
			child.on("error", () => {}); // unhandled, it would crash pi
			registry.runs.set(run.id, run);
			return {
				content: [{ type: "text", text: `Started run ${run.id}: mh agent run ${quote(args)}\nA message arrives when it ends.` }],
				details: { id: run.id, args },
			};
		},
	});

	// Only while pi is idle: Esc drops a message queued during a turn, and one sent during /compact starts a run next to it.
	function deliver(ctx: ExtensionContext, session: string) {
		const ended = [...registry.runs.values()].filter((run) => run.session === session && run.code !== undefined);
		// pi still counts as idle just after the user's Enter, and refuses the prompt if another turn starts then.
		if (ended.length > 0 && (!ctx.isIdle() || Date.now() - lastInput < INPUT_GRACE)) return;
		clearInterval(delivery);
		delivery = undefined;
		ended.forEach((run, i) => {
			registry.runs.delete(run.id);
			pi.sendMessage(runMessage(run), { triggerTurn: i === ended.length - 1 });
		});
	}

	for (const type of ["mh-role", "mh-context", "mh-stop", "mh-agent-run"]) {
		pi.registerMessageRenderer<{ command?: string; args?: unknown }>(type, (message, { expanded, outputPad, keyHint }, theme) => {
			const lines = String(message.content).trim().split("\n");
			if (expanded || lines.length <= 5) return undefined; // pi's own rendering
			const { command, args } = message.details ?? {};
			const title = command ? `/${command} ${args}`.trim() : lines[0];
			return new Text(`${theme.fg("customMessageLabel", `[${type}]`)} ${title} ${theme.fg("dim", `(${lines.length} lines, ${keyHint("app.tools.expand", "to expand")})`)}`, outputPad, 0);
		});
	}
}
