#!/usr/bin/env python3
# A stand-in for `pi --mode rpc`: echoes prompts as assistant messages.
import json, sys, os
with open(os.environ.get("FAKEPI_ARGS", "/dev/null"), "w") as f:
    json.dump(sys.argv[1:], f)
for line in sys.stdin:
    msg = json.loads(line)
    t = msg.get("type")
    def out(o):
        sys.stdout.write(json.dumps(o) + "\n"); sys.stdout.flush()
    if t == "exit":
        break
    if t == "abort":
        out({"type": "agent_settled"})
        continue
    if t == "prompt":
        m = msg["message"]
        if m == "hang":
            continue
        if m == "die":
            sys.exit(3)
        out({"type": "message_update", "assistantMessageEvent": {"type": "toolcall_start", "toolName": "bash"}})
        out({"type": "message_end", "message": {"role": "assistant", "content": [{"type": "thinking", "thinking": "hmm"}, {"type": "toolCall", "name": "bash", "arguments": {"cmd": "ls", "a": "<b>&"}}]}})
        out({"type": "message_end", "message": {"role": "toolResult", "content": [{"type": "text", "text": "a.txt"}, {"type": "image"}]}})
        out({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "delta": "echo"}})
        if m != "silent":
            out({"type": "message_end", "message": {"role": "assistant", "content": [{"type": "text", "text": "echo: " + m + (" +%d images" % len(msg.get("images", [])) if msg.get("images") else "")}]}})
        out({"type": "agent_settled"})
