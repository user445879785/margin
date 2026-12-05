#!/usr/bin/env python3
"""myword: track whether you keep your word to yourself."""
import json, os, sys, time
from datetime import datetime
from pathlib import Path

DB = Path(os.environ.get("MYWORD_DB", Path.home() / "Documents" / "myword.json"))
REMINDER = "The market will still be there. There is no rush."

def load():
    if DB.exists():
        return json.loads(DB.read_text(encoding="utf-8"))
    return {"promises": [], "urges": []}

def save(d):
    DB.parent.mkdir(parents=True, exist_ok=True)
    tmp = DB.with_suffix(".tmp")
    tmp.write_text(json.dumps(d, indent=2), encoding="utf-8")
    tmp.replace(DB)

def now():
    return datetime.now().isoformat(timespec="minutes")

def add(d, text):
    if not text:
        return print('Usage: add "I will not trade today"')
    d["promises"].append({"text": text, "made": now(), "result": None, "note": ""})
    save(d)
    print(f"Promise #{len(d['promises'])} saved. {REMINDER}")

def close(d, result, args):
    if not args or not args[0].isdigit() or not 0 < int(args[0]) <= len(d["promises"]):
        return print(f"Usage: {result} NUMBER [note]")
    p = d["promises"][int(args[0]) - 1]
    if p["result"]:
        return print("Already closed. History stays honest.")
    p.update(result=result, note=" ".join(args[1:]), closed=now())
    save(d)
    print("Word kept. Well done." if result == "kept"
          else "Logged honestly. Don't chase it. Tell someone you trust, then make a new small promise.")

def status(d):
    done = sorted((p for p in d["promises"] if p["result"]), key=lambda p: p["closed"])
    kept = sum(p["result"] == "kept" for p in done)
    streak = 0
    for p in reversed(done):
        if p["result"] != "kept":
            break
        streak += 1
    score = f"{100 * kept // len(done)}%" if done else "no data yet"
    print(f"Kept: {kept}/{len(done)} ({score})   Streak: {streak}   Urges logged: {len(d['urges'])}")
    for i, p in enumerate(d["promises"], 1):
        if not p["result"]:
            print(f"  open #{i}: {p['text']}  (since {p['made']})")
    print(REMINDER)

def urge(d, minutes=20):
    entry = {"at": now(), "waited": False}
    d["urges"].append(entry)
    save(d)
    print(f"Wait {minutes} minutes. Stand up, leave the screen, call someone. Ctrl+C to stop.")
    try:
        end = time.time() + minutes * 60
        while time.time() < end:
            left = int(end - time.time())
            print(f"\r{left // 60:02d}:{left % 60:02d} ", end="", flush=True)
            time.sleep(1)
        entry["waited"] = True
        print("\nYou waited it out.")
    except KeyboardInterrupt:
        print("\nStopped early. Message someone now.")
    save(d)

HELP = """add TEXT      make a promise
kept N        you kept promise N
broke N       you broke promise N
urge          20 minute wait timer
status        score and open promises
quit          exit"""

def run(d, argv):
    cmd, args = argv[0].lower(), argv[1:]
    if cmd == "add": add(d, " ".join(args).strip('"'))
    elif cmd in ("kept", "broke"): close(d, cmd, args)
    elif cmd == "status": status(d)
    elif cmd == "urge": urge(d)
    else: print(HELP)

def main():
    if len(sys.argv) > 1:
        return run(load(), sys.argv[1:])
    status(load()); print(HELP)
    while True:
        try:
            line = input("word> ").split()
        except (EOFError, KeyboardInterrupt):
            break
        if line and line[0] in ("quit", "exit"):
            break
        if line:
            run(load(), line)

if __name__ == "__main__":
    main()
