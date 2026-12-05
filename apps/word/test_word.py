"""Tests for word.py: python3 -m unittest -v test_word  (from apps/word)."""
import json
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
WORD = os.path.join(HERE, "word.py")
REMINDER = "The market will still be there. There is no rush."


class Base(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.file = os.path.join(self.tmp.name, "Documents", "myword.json")  # folder must be created

    def tearDown(self):
        self.tmp.cleanup()

    def word(self, *args, stdin=None, seconds=None):
        env = dict(os.environ, MYWORD_FILE=self.file)
        if seconds:
            env["MYWORD_URGE_SECONDS"] = str(seconds)
        return subprocess.run([sys.executable, "-I", WORD, *args], input=stdin, env=env,
                              capture_output=True, text=True, timeout=60)

    def put(self, text):
        os.makedirs(os.path.dirname(self.file), exist_ok=True)
        with open(self.file, "w", encoding="utf-8") as f:
            f.write(text)

    def data(self):
        with open(self.file, encoding="utf-8") as f:
            return json.load(f)


class Commands(Base):
    def test_add_creates_file_and_folder(self):
        r = self.word("add", "Walk", "for", "20", "minutes")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("Promise 1: Walk for 20 minutes", r.stdout)
        p = self.data()["promises"][0]
        self.assertEqual((p["id"], p["text"], p["status"]), (1, "Walk for 20 minutes", "open"))

    def test_add_empty_refused(self):
        r = self.word("add")
        self.assertEqual(r.returncode, 1)
        self.assertFalse(os.path.exists(self.file))

    def test_kept_and_broke(self):
        self.word("add", "one")
        self.word("add", "two")
        self.assertEqual(self.word("kept", "1").returncode, 0)
        self.assertEqual(self.word("broke", "#2").returncode, 0)
        st = [p["status"] for p in self.data()["promises"]]
        self.assertEqual(st, ["kept", "broke"])

    def test_closed_promise_cannot_change(self):
        self.word("add", "one")
        self.word("kept", "1")
        with open(self.file) as f:
            before = f.read()
        for cmd in ("kept", "broke"):
            r = self.word(cmd, "1")
            self.assertEqual(r.returncode, 1)
            self.assertIn("can't be edited", r.stdout)
        with open(self.file) as f:
            self.assertEqual(f.read(), before)

    def test_bad_numbers(self):
        self.word("add", "one")
        self.assertEqual(self.word("kept", "9").returncode, 1)
        self.assertEqual(self.word("kept", "x").returncode, 1)
        self.assertEqual(self.word("kept").returncode, 1)
        self.assertEqual(self.data()["promises"][0]["status"], "open")

    def test_ids_never_reused(self):
        self.word("add", "a")
        self.word("add", "b")
        d = self.data()
        d["promises"].pop()  # even if a promise vanished from the file by hand
        self.put(json.dumps(d))
        self.word("add", "c")
        self.assertEqual([p["id"] for p in self.data()["promises"]], [1, 3])

    def test_status_score_streak_open(self):
        for t in "abcde":
            self.word("add", t)
        for n, c in ((1, "kept"), (2, "kept"), (3, "broke"), (4, "kept")):
            self.word(c, str(n))
        out = self.word("status").stdout
        self.assertIn(REMINDER, out)
        self.assertIn("75%", out)
        self.assertIn("3 kept, 1 broke", out)
        self.assertIn("Streak: 1 kept in a row  (best 2)", out)
        self.assertIn("Open promises (1)", out)
        self.assertIn("5. e", out)

    def test_status_empty(self):
        out = self.word("status").stdout
        self.assertIn("none yet", out)
        self.assertIn("No open promises", out)

    def test_unknown_command(self):
        self.assertEqual(self.word("buy").returncode, 1)

    def test_stdlib_only_and_offline(self):
        with open(WORD, encoding="utf-8") as f:
            src = f.read()
        for bad in ("urllib", "socket", "requests", "http", "subprocess", "chart"):
            self.assertNotIn(bad, src)


class Urge(Base):
    def test_urge_waits_and_finishes(self):
        r = self.word("urge", seconds=2)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("Time's up", r.stdout)
        self.assertIn(REMINDER, r.stdout)
        d = self.data()
        self.assertEqual((d["urge_until"], d["urges_done"]), (0, 1))

    def test_urge_default_is_20_minutes(self):
        sys.path.insert(0, HERE)
        import word
        self.assertEqual(word.URGE_SECONDS, 1200)

    def test_urge_resumes_after_leaving(self):
        import time
        env = dict(os.environ, MYWORD_FILE=self.file)
        p = subprocess.Popen([sys.executable, "-I", WORD, "urge"], env=env,
                             stdout=subprocess.DEVNULL)
        time.sleep(1.5)
        p.kill()  # leaving (or a restart) keeps the timer in the file
        p.wait()
        out = self.word("status").stdout
        self.assertRegex(out, r"Urge:\s+(19:5\d|20:00) still to wait")

    def test_clock_jump_back_does_not_lengthen(self):
        self.word("add", "x")
        d = self.data()
        d["urge_until"] = 9e12
        self.put(json.dumps(d))
        self.assertIn("20:00", self.word("status").stdout)


class Interactive(Base):
    def test_prompt_session(self):
        r = self.word(stdin="add Drink water\nadd Sleep early\nkept 1\nstatus\nquit\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn(REMINDER, r.stdout)
        self.assertIn("word>", r.stdout)
        self.assertIn("100%", r.stdout)
        self.assertIn("2. Sleep early", r.stdout)

    def test_end_of_input_leaves(self):
        self.assertEqual(self.word(stdin="").returncode, 0)

    def test_errors_do_not_leave_prompt(self):
        r = self.word(stdin="kept 4\nnonsense\nadd ok\nstatus\n")
        self.assertIn("no promise number 4", r.stdout)
        self.assertIn("Unknown command", r.stdout)
        self.assertIn("1. ok", r.stdout)

    def test_data_survives_between_runs(self):
        self.word(stdin="add keep me\nquit\n")
        self.assertIn("1. keep me", self.word("status").stdout)


class Files(Base):
    def test_damaged_file_is_kept_aside(self):
        self.put("{not json")
        r = self.word("add", "fresh")
        self.assertIn("kept as", r.stdout)
        aside = [f for f in os.listdir(os.path.dirname(self.file)) if ".bad-" in f]
        self.assertEqual(len(aside), 1)
        with open(os.path.join(os.path.dirname(self.file), aside[0])) as f:
            self.assertEqual(f.read(), "{not json")
        self.assertEqual(self.data()["promises"][0]["text"], "fresh")

    def test_default_path_is_documents(self):
        sys.path.insert(0, HERE)
        import word
        saved = os.environ.pop("MYWORD_FILE", None)
        try:
            if os.geteuid() == 0:
                self.assertEqual(word.data_path(), "/root/Documents/myword.json")
        finally:
            if saved:
                os.environ["MYWORD_FILE"] = saved


if __name__ == "__main__":
    unittest.main()
