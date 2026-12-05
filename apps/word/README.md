# word

A tiny promise tracker for the Margin tablet: do I keep the promises I make to myself?
`word.py` is the user's own file (one Python 3 file, standard library only, no network, no
trading or market data). It is kept here exactly as the user wrote it.

    word                 interactive prompt
    word add TEXT        make a promise
    word kept N [note]   close it as kept (final)
    word broke N [note]  close it as broken (final)
    word urge            20 minute wait timer
    word status          score, streak, open promises

A closed promise can't be changed again ("Already closed").
Data: `~/Documents/myword.json`, which is `/root/Documents/myword.json` inside Alpine
(`MYWORD_DB` overrides the path). It is the user's own data and never goes in this repo.

Install or update on the tablet: Terminal > Clipboard > "Word: install or update...".
That puts the file in `/usr/local/bin/word` in Alpine (`/data/alpine`), which Margin's `update`
and a restart leave alone; `/root/Documents` is never touched by it.

Tests: `cd apps/word && python3 -m unittest test_word`.
