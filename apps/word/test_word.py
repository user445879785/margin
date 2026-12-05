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
        self.file = os.path.join(self.tmp.name, "Documents", "myword.json")  # folder doesn't exist yet

    def tearDown(self):
        self.tmp.cleanup()

    def env(self):
        return dict(os.environ, MYWORD_DB=self.file)

    def word(self, *args, stdin=None):
        return subprocess.run([sys.executable, "-I", WORD, *args], input=stdin, env=self.env(),
                              capture_output=True, text=True, timeout=60)

    def read(self):
        with open(self.file, encoding="utf-8") as f:
            return f.read()

    def data(self):
        return json.loads(self.read())


class Commands(Base):
    def test_add_creates_folder_and_file(self):
        r = self.word("add", "Walk", "for", "20", "minutes")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("Promise #1 saved", r.stdout)
        p = self.data()["promises"][0]
        self.assertEqual((p["text"], p["result"]), ("Walk for 20 minutes", None))

    def test_add_without_text_saves_nothing(self):
        self.assertIn("Usage", self.word("add").stdout)
        self.assertFalse(os.path.exists(self.file))

    def test_kept_and_broke(self):
        self.word("add", "one")
        self.word("add", "two")
        self.assertIn("kept", self.word("kept", "1").stdout.lower())
        self.word("broke", "2", "too", "tired")
        ps = self.data()["promises"]
        self.assertEqual([p["result"] for p in ps], ["kept", "broke"])
        self.assertEqual(ps[1]["note"], "too tired")

    def test_closed_promise_cannot_be_edited(self):
        self.word("add", "one")
        self.word("kept", "1")
        before = self.read()
        for cmd in ("kept", "broke"):
            self.assertIn("Already closed", self.word(cmd, "1", "changed my mind").stdout)
        self.assertEqual(self.read(), before)

    def test_bad_numbers_change_nothing(self):
        self.word("add", "one")
        before = self.read()
        for args in (("kept", "9"), ("kept", "0"), ("kept", "x"), ("broke",)):
            self.assertIn("Usage", self.word(*args).stdout)
        self.assertEqual(self.read(), before)

    def test_status_score_streak_open(self):
        for t in "abcde":
            self.word("add", t)
        for n, c in ((1, "kept"), (2, "kept"), (3, "broke"), (4, "kept")):
            self.word(c, str(n))
        out = self.word("status").stdout
        self.assertIn("Kept: 3/4 (75%)", out)
        self.assertIn("Streak: 1", out)
        self.assertIn("open #5: e", out)
        self.assertNotIn("open #1", out)
        self.assertIn(REMINDER, out)

    def test_status_empty(self):
        out = self.word("status").stdout
        self.assertIn("no data yet", out)
        self.assertIn(REMINDER, out)

    def test_add_shows_reminder(self):
        self.assertIn(REMINDER, self.word("add", "x").stdout)


class Interactive(Base):
    def test_prompt_session(self):
        r = self.word(stdin="add Drink water\nadd Sleep early\nkept 1\nstatus\nquit\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("word>", r.stdout)
        self.assertIn("Kept: 1/1 (100%)", r.stdout)
        self.assertIn("open #2: Sleep early", r.stdout)
        self.assertEqual([p["result"] for p in self.data()["promises"]], ["kept", None])

    def test_end_of_input_leaves(self):
        self.assertEqual(self.word(stdin="").returncode, 0)

    def test_data_survives_between_runs(self):
        self.word(stdin="add keep me\nquit\n")
        self.assertIn("open #1: keep me", self.word("status").stdout)


class Urge(Base):
    def test_urge_is_20_minutes_and_logged(self):
        p = subprocess.Popen([sys.executable, "-I", "-u", WORD, "urge"], env=self.env(),
                             stdout=subprocess.PIPE, text=True)
        try:
            first = p.stdout.readline()
        finally:
            p.kill()
            p.wait()
            p.stdout.close()
        self.assertIn("Wait 20 minutes", first)
        self.assertEqual(len(self.data()["urges"]), 1)  # saved before the wait starts

    def test_urge_waited_out(self):
        code = ("import sys; sys.path.insert(0, %r); import word; d = word.load(); word.urge(d, 0.02)"
                % HERE)
        r = subprocess.run([sys.executable, "-c", code], env=self.env(), capture_output=True,
                           text=True, timeout=60)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("You waited it out", r.stdout)
        self.assertTrue(self.data()["urges"][0]["waited"])
        self.assertIn("Urges logged: 1", self.word("status").stdout)


class Files(Base):
    def test_default_path_is_documents_under_home(self):
        env = {k: v for k, v in os.environ.items() if k != "MYWORD_DB"}
        env["HOME"] = self.tmp.name
        subprocess.run([sys.executable, "-I", WORD, "add", "x"], env=env, capture_output=True,
                       timeout=60)
        self.assertTrue(os.path.exists(self.file))  # <HOME>/Documents/myword.json = /root/... on the tablet

    def test_standard_library_only_and_offline(self):
        with open(WORD, encoding="utf-8") as f:
            src = f.read()
        for bad in ("urllib", "socket", "requests", "http", "subprocess", "chart", "ticker"):
            self.assertNotIn(bad, src)


if __name__ == "__main__":
    unittest.main()
