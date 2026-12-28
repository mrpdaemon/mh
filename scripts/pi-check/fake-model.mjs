// A model server for pi that answers with queued replies and saves what it was asked. README.md has the formats.
import { appendFileSync, existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { join } from "node:path";

const dir = process.argv[2];
if (!dir) {
	console.error("usage: node fake-model.mjs <folder>");
	process.exit(2);
}
for (const sub of ["replies", "requests"]) mkdirSync(join(dir, sub), { recursive: true });

const log = (line) => appendFileSync(join(dir, "server.log"), `${new Date().toISOString()} ${line}\n`);

function nextReply(queue) {
	const path = join(dir, "replies", `${queue}.jsonl`);
	if (!existsSync(path)) return {};
	const [first, ...rest] = readFileSync(path, "utf8").split("\n").filter((line) => line.trim());
	writeFileSync(`${path}.new`, rest.map((line) => `${line}\n`).join(""));
	renameSync(`${path}.new`, path);
	return first ? JSON.parse(first) : {};
}

const text = (content) => (typeof content === "string" ? content : (content ?? []).map((part) => part.text ?? "").join("\n"));

let requests = 0;

async function answer(req, res) {
	let body = "";
	for await (const chunk of req) body += chunk;
	const request = JSON.parse(body);
	const id = String(++requests).padStart(4, "0");
	const system = request.messages.find(({ role }) => role === "system" || role === "developer");
	const queue = /context summarization assistant/.test(text(system?.content)) ? "compaction" : request.model;
	const reply = nextReply(queue);
	writeFileSync(join(dir, "requests", `${id}-${queue}.json`), JSON.stringify(request, null, 2));
	log(`${id} ${queue} asked, reply ${JSON.stringify(reply)}`);
	res.on("close", () => log(`${id} ${queue} ${res.writableFinished ? "answered" : "given up by pi"}`));

	await new Promise((resolve) => setTimeout(resolve, reply.delay ?? 0));
	if (res.destroyed) return;
	if (reply.status) {
		res.writeHead(reply.status, { "content-type": "application/json" });
		res.end(JSON.stringify({ error: { message: reply.text ?? "a failure on request" } }));
		return;
	}
	const chunk = (fields) =>
		res.write(`data: ${JSON.stringify({ id: `fake-${id}`, object: "chat.completion.chunk", created: 0, model: request.model, ...fields })}\n\n`);
	const choice = (delta, finish_reason = null) => chunk({ choices: [{ index: 0, delta, finish_reason }] });
	const tools = reply.tools ?? [];
	const content = reply.text ?? (tools.length ? "" : queue === "compaction" ? "A summary of the conversation." : "OK.");
	res.writeHead(200, { "content-type": "text/event-stream" });
	choice({ role: "assistant", content });
	tools.forEach(({ name, args }, index) =>
		choice({ tool_calls: [{ index, id: `call-${id}-${index}`, type: "function", function: { name, arguments: JSON.stringify(args) } }] }),
	);
	choice({}, tools.length ? "tool_calls" : "stop");
	const prompt_tokens = reply.tokens ?? 1000;
	chunk({ choices: [], usage: { prompt_tokens, completion_tokens: 10, total_tokens: prompt_tokens + 10 } });
	res.end("data: [DONE]\n\n");
}

const server = createServer((req, res) => {
	if (req.method !== "POST" || !req.url.endsWith("/chat/completions")) {
		log(`unexpected ${req.method} ${req.url}`);
		res.writeHead(404).end();
		return;
	}
	answer(req, res).catch((error) => {
		log(`failed: ${error.stack}`);
		res.destroy();
	});
});
server.listen(0, "127.0.0.1", () => writeFileSync(join(dir, "port"), String(server.address().port)));
