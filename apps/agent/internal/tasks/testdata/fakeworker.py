#!/usr/bin/env python3
# A stand-in for a worker's `pi --mode rpc`, driven by the task's goal:
#   goal "block ..."  first turn asks Hanz ("BLOCKED: which branch?"), later turns finish
#   goal "hang ..."   never answers until aborted
#   goal "die ..."    exits mid-turn
#   anything else     uses a tool and reports "report: <goal>"
import json, os, sys

args = sys.argv[1:]
prompts = [args[i + 1] for i, a in enumerate(args) if a == "--append-system-prompt" and i + 1 < len(args)]
goal = ""
for p in prompts:
    if "Goal: " in p:
        goal = p.split("Goal: ", 1)[1].split("\n", 1)[0]
out_path = os.environ.get("FAKE_OUT")
if out_path:
    with open(out_path, "w") as f:
        json.dump({"args": args, "artifact_dir": os.environ.get("NEOPOKE_ARTIFACT_DIR"), "role": os.environ.get("NEOPOKE_ROLE")}, f)

def out(o):
    sys.stdout.write(json.dumps(o) + "\n")
    sys.stdout.flush()

turns = 0
for line in sys.stdin:
    msg = json.loads(line)
    t = msg.get("type")
    if t == "exit":
        break
    if t == "abort":
        out({"type": "agent_settled"})
        continue
    if t != "prompt":
        continue
    turns += 1
    if goal.startswith("hang"):
        continue
    if goal.startswith("die"):
        sys.exit(3)
    out({"type": "message_update", "assistantMessageEvent": {"type": "toolcall_start", "toolName": "bash"}})
    if goal.startswith("block") and turns == 1:
        text = "Let me check.\n  BLOCKED: which branch?\n"
    elif goal.startswith("block"):
        n = len(msg.get("images") or [])
        text = "done with " + msg["message"] + (" +%d images" % n if n else "")
    else:
        text = "report: " + goal
    out({"type": "message_end", "message": {"role": "assistant", "content": [{"type": "text", "text": text}]}})
    out({"type": "agent_settled"})
