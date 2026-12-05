#!/usr/bin/env python3
"""word: do I keep my promises to myself?

One file, Python 3, standard library only.

  word                 open the interactive prompt
  word add TEXT        make a promise
  word kept N          close promise N as kept
  word broke N         close promise N as broken
  word urge            wait 20 minutes before acting on an urge
  word status          score, streak, open promises

A closed promise is final: there is no command to edit, reopen or delete it.
Data: /root/Documents/myword.json (override with the MYWORD_FILE variable).
"""
import json
import os
import sys
import textwrap
import time
from datetime import datetime

REMINDER = "The market will still be there. There is no rush."
URGE_SECONDS = 20 * 60
MAX_TEXT = 280
WIDTH = 72

HELP = """Commands:
  add TEXT    make a promise to yourself
  kept N      promise N was kept (final)
  broke N     promise N was broken (final)
  urge        wait 20 minutes before you act
  status      score, streak and open promises
  quit        leave
A closed promise can't be edited."""


def data_path():
    env = os.environ.get("MYWORD_FILE")
    if env:
        return env
    if hasattr(os, "geteuid") and os.geteuid() == 0:
        return "/root/Documents/myword.json"
    return os.path.join(os.path.expanduser("~"), "Documents", "myword.json")


def now_iso():
    return datetime.now().astimezone().isoformat(timespec="seconds")


def urge_length():
    try:
        return max(1, int(os.environ.get("MYWORD_URGE_SECONDS", URGE_SECONDS)))
    except ValueError:
        return URGE_SECONDS


class Store:
    """The promises on disk. Closed promises are never changed."""

    def __init__(self, path):
        self.path = path
        self.data = {"version": 1, "next_id": 1, "promises": [], "urge_until": 0, "urges_done": 0}
        self.note = ""
        self.load()

    def load(self):
        try:
            with open(self.path, encoding="utf-8") as f:
                data = json.load(f)
            if not isinstance(data, dict) or not isinstance(data.get("promises"), list):
                raise ValueError("not a word file")
        except FileNotFoundError:
            return
        except (ValueError, OSError):
            # Never overwrite something we can't read: put it aside and say so.
            aside = self.path + ".bad-" + time.strftime("%Y%m%d-%H%M%S")
            try:
                os.replace(self.path, aside)
                self.note = "Your file couldn't be read. It is kept as " + aside
            except OSError:
                self.note = "Your file couldn't be read and was left alone."
            return
        self.data.update(data)
        top = max([p.get("id", 0) for p in self.data["promises"]] + [0])
        self.data["next_id"] = max(int(self.data.get("next_id", 1)), top + 1)

    def save(self):
        folder = os.path.dirname(self.path)
        if folder:
            os.makedirs(folder, exist_ok=True)
        tmp = self.path + ".tmp"
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(self.data, f, indent=2, ensure_ascii=False)
            f.write("\n")
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, self.path)

    @property
    def promises(self):
        return self.data["promises"]

    def get(self, n):
        for p in self.promises:
            if p["id"] == n:
                return p
        return None

    def add(self, text):
        text = " ".join(text.split())
        if not text:
            raise ValueError("Say what you promise, e.g.: add walk for 20 minutes")
        if len(text) > MAX_TEXT:
            raise ValueError("Keep it under %d characters." % MAX_TEXT)
        p = {"id": self.data["next_id"], "text": text, "status": "open",
             "created": now_iso(), "closed": None}
        self.data["next_id"] += 1
        self.promises.append(p)
        self.save()
        return p

    def close(self, n, status):
        p = self.get(n)
        if p is None:
            raise ValueError("There is no promise number %d." % n)
        if p["status"] != "open":
            raise ValueError("Promise %d is already closed (%s). Closed promises can't be edited."
                             % (n, p["status"]))
        p["status"] = status
        p["closed"] = now_iso()
        self.save()
        return p

    def closed(self):
        done = [p for p in self.promises if p["status"] in ("kept", "broke")]
        return sorted(done, key=lambda p: (p.get("closed") or "", p["id"]))

    def score(self):
        done = self.closed()
        kept = sum(1 for p in done if p["status"] == "kept")
        return kept, len(done) - kept

    def streaks(self):
        """(current, best): promises kept in a row, in the order they were closed."""
        current = best = 0
        for p in self.closed():
            current = current + 1 if p["status"] == "kept" else 0
            best = max(best, current)
        return current, best

    def urge_left(self):
        """Seconds left of a running urge wait (0 = none)."""
        left = self.data.get("urge_until", 0) - time.time()
        # A clock that jumped back must not make the wait longer than it is.
        return int(min(max(left, 0), urge_length()) + 0.999) if left > 0 else 0

    def start_urge(self):
        self.data["urge_until"] = time.time() + urge_length()
        self.save()

    def finish_urge(self, completed):
        self.data["urge_until"] = 0
        if completed:
            self.data["urges_done"] = int(self.data.get("urges_done", 0)) + 1
        self.save()


def wrap(text, first, rest):
    return textwrap.fill(text, WIDTH, initial_indent=first, subsequent_indent=rest)


def mmss(s):
    return "%d:%02d" % (s // 60, s % 60)


def cmd_add(st, args):
    p = st.add(" ".join(args))
    print(wrap(p["text"], "Promise %d: " % p["id"], "  "))
    print("Close it later with: kept %d  or  broke %d" % (p["id"], p["id"]))


def number(args, word):
    if len(args) != 1:
        raise ValueError("Which promise? e.g.: %s 3" % word)
    try:
        return int(args[0].lstrip("#"))
    except ValueError:
        raise ValueError("%r is not a promise number. e.g.: %s 3" % (args[0], word))


def cmd_close(st, args, status):
    p = st.close(number(args, status), status)
    print(wrap(p["text"], "Promise %d: " % p["id"], "  "))
    if status == "kept":
        print("Kept. That counts, and it stays.")
    else:
        print("Broke. Noted, and it stays. Make the next one smaller and keep it.")


def cmd_status(st, args=()):
    kept, broke = st.score()
    total = kept + broke
    print(REMINDER)
    print()
    if total:
        print("Score:  %d%%  (%d kept, %d broke)" % (round(100 * kept / total), kept, broke))
    else:
        print("Score:  none yet, no promise is closed")
    cur, best = st.streaks()
    print("Streak: %d kept in a row  (best %d)" % (cur, best))
    left = st.urge_left()
    if left:
        print("Urge:   %s still to wait (type: urge)" % mmss(left))
    opens = [p for p in st.promises if p["status"] == "open"]
    print()
    if not opens:
        print("No open promises. Add one: add TEXT")
    else:
        print("Open promises (%d):" % len(opens))
        for p in opens:
            print(wrap(p["text"], "  %d. " % p["id"], "     "))


def cmd_urge(st, args=()):
    left = st.urge_left()
    if left:
        print("You are already waiting.")
    else:
        st.start_urge()
        left = st.urge_left()
        n = urge_length()
        print("Wait %s before you do anything." % ("%d minutes" % (n // 60) if n >= 60 else "%d seconds" % n))
    print(REMINDER)
    print("Ctrl-C stops the timer. Leaving keeps it running.")
    tty = sys.stdout.isatty()
    try:
        while True:
            left = st.urge_left()
            if left <= 0:
                break
            line = "  %s left" % mmss(left)
            if tty:
                sys.stdout.write("\r" + line + "   ")
                sys.stdout.flush()
            elif left % 60 == 0 or left <= 5:
                print(line)
            time.sleep(1)
    except KeyboardInterrupt:
        st.finish_urge(False)
        print("\nStopped early. That's allowed. Nothing was lost.")
        return
    st.finish_urge(True)
    if tty:
        sys.stdout.write("\r" + " " * 24 + "\r")
    print("Time's up. You waited. Now decide calmly.")
    print(REMINDER)


COMMANDS = {
    "add": cmd_add,
    "kept": lambda st, a: cmd_close(st, a, "kept"),
    "broke": lambda st, a: cmd_close(st, a, "broke"),
    "status": cmd_status,
    "urge": cmd_urge,
}


QUIT, OK, FAILED = "quit", "ok", "failed"


def run(st, line):
    """Run one command line. Returns QUIT, OK or FAILED (it prints its own messages)."""
    parts = line.split()
    if not parts:
        return OK
    name, args = parts[0].lower(), parts[1:]
    if name in ("quit", "exit", "q"):
        return QUIT
    if name in ("help", "?", "-h", "--help"):
        print(HELP)
        return OK
    fn = COMMANDS.get(name)
    if fn is None:
        print("Unknown command %r. Type help." % name)
        return FAILED
    if name == "add":
        # keep the text as typed; only the command word is cut off
        args = [line.strip()[len(parts[0]):].strip()]
    try:
        fn(st, args)
    except ValueError as e:
        print(e)
        return FAILED
    except OSError as e:
        print("Couldn't save: %s" % e)
        return FAILED
    return OK


def interactive(st):
    if st.note:
        print(st.note)
    print("Type help for the commands, quit to leave.")
    print()
    cmd_status(st)
    while True:
        print()
        try:
            line = input("word> ")
        except (EOFError, KeyboardInterrupt):
            print()
            return
        if run(st, line) == QUIT:
            return


def main(argv):
    st = Store(data_path())
    if not argv:
        interactive(st)
        return 0
    if st.note:
        print(st.note)
    if argv[0].lower() == "add":
        # the shell already split the words: join them back
        line = "add " + " ".join(argv[1:])
    else:
        line = " ".join(argv)
    return 1 if run(st, line) == FAILED else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
