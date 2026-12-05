# word

A tiny promise tracker for the Margin tablet: do I keep the promises I make to myself?
One Python 3 file, standard library only, no network, no trading or market data.

    word                 interactive prompt
    word add TEXT        make a promise
    word kept N          close it as kept (final)
    word broke N         close it as broken (final)
    word urge            wait 20 minutes (the timer survives leaving the program)
    word status          score, streak, open promises

Closed promises can't be edited, reopened or deleted by any command.
Data: `/root/Documents/myword.json` inside Alpine (`MYWORD_FILE` overrides it; it is the
user's own data and never goes in this repo).

Install or update on the tablet: Terminal > Clipboard > "Word: install or update...".
That puts the file in `/usr/local/bin/word` in Alpine (`/data/alpine`), which Margin's `update`
and a restart leave alone; the data file lives in `/root/Documents` and is never touched by it.

Tests: `cd apps/word && python3 -m unittest test_word`.
