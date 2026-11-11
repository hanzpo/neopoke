#!/usr/bin/env python3
# A stand-in for `pi --mode rpc`: echoes prompts as assistant messages.
import json, sys, os, time
with open(os.environ.get("FAKEPI_ARGS", "/dev/null"), "w") as f:
    json.dump(sys.argv[1:], f)
def out(o):
    sys.stdout.write(json.dumps(o) + "\n"); sys.stdout.flush()
def read():
    line = sys.stdin.readline()
    return json.loads(line) if line else None
def steer(msg):
    # pi queues the steer, then answers the command.
    out({"type": "queue_update", "steering": [msg["message"]], "followUp": []})
    out({"type": "response", "command": "steer", "success": True})
busy = False  # a prompt is still running (hang); an abort then ends it
while True:
    msg = read()
    if msg is None:
        break
    t = msg.get("type")
    if t == "exit":
        break
    if t == "abort":
        if busy:
            busy = False
            out({"type": "agent_settled"})
        continue
    if t == "steer":
        # Arrived while idle: it waits in the queue for the next prompt.
        steer(msg)
        continue
    if t == "clear_queue":
        out({"type": "queue_update", "steering": [], "followUp": []})
        out({"type": "response", "command": "clear_queue", "success": True})
        continue
    if t == "prompt":
        m = msg["message"]
        if m == "hang":
            busy = True
            continue
        if m == "deaf":
            # Runs on and never settles, abort or not.
            continue
        if m == "slow":
            # Answers after a while, ignoring an abort that arrives meanwhile.
            time.sleep(0.3)
            out({"type": "message_end", "message": {"role": "assistant", "stopReason": "stop", "content": [{"type": "text", "text": "echo: slow"}]}})
            out({"type": "agent_settled"})
            continue
        if m == "die":
            sys.exit(3)
        if m == "wait":
            # A tool step with narration, then the turn stalls until a steer arrives.
            out({"type": "message_end", "message": {"role": "assistant", "stopReason": "toolUse", "content": [{"type": "text", "text": "checking"}, {"type": "toolCall", "name": "bash", "arguments": {}}]}})
            s = read()
            steer(s)
            out({"type": "queue_update", "steering": [], "followUp": []})
            out({"type": "message_end", "message": {"role": "user", "content": [{"type": "text", "text": s["message"]}]}})
            out({"type": "message_end", "message": {"role": "assistant", "stopReason": "stop", "content": [{"type": "text", "text": "echo: wait + " + s["message"]}]}})
            out({"type": "agent_settled"})
            continue
        if m == "badkey":
            # The provider rejects the call: pi ends the step with an error and no text.
            out({"type": "message_end", "message": {"role": "assistant", "stopReason": "error", "content": [], "errorMessage": "401: {\"type\":\"authentication_error\",\"code\":\"api_key_expired\",\"message\":\"This API key has expired.\"}"}})
            out({"type": "agent_settled"})
            continue
        if m == "flaky":
            # A failed call that pi retries successfully.
            out({"type": "message_end", "message": {"role": "assistant", "stopReason": "error", "content": [], "errorMessage": "overloaded"}})
            out({"type": "message_end", "message": {"role": "assistant", "stopReason": "stop", "content": [{"type": "text", "text": "echo: flaky"}]}})
            out({"type": "agent_settled"})
            continue
        if m == "racy":
            # Answers, then goes idle late enough for a steer to land after the run.
            out({"type": "message_end", "message": {"role": "assistant", "stopReason": "stop", "content": [{"type": "text", "text": "echo: racy"}]}})
            time.sleep(0.3)
            out({"type": "agent_settled"})
            continue
        out({"type": "message_update", "assistantMessageEvent": {"type": "toolcall_start", "toolName": "bash"}})
        out({"type": "message_end", "message": {"role": "assistant", "content": [{"type": "thinking", "thinking": "hmm"}, {"type": "toolCall", "name": "bash", "arguments": {"cmd": "ls", "a": "<b>&"}}]}})
        out({"type": "message_end", "message": {"role": "toolResult", "content": [{"type": "text", "text": "a.txt"}, {"type": "image"}]}})
        out({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "delta": "echo"}})
        if m != "silent":
            out({"type": "message_end", "message": {"role": "assistant", "content": [{"type": "text", "text": "echo: " + m + (" +%d images" % len(msg.get("images", [])) if msg.get("images") else "")}]}})
        out({"type": "agent_settled"})
