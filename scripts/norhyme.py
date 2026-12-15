#!/usr/bin/env python3
"""Derive internal/prosody/data/norhyme.txt: the entries of commonwords.txt
the rhyme menus never offer as a line's end word: what is not an
ordinary lowercase English word (names, places, abbreviations), plus the
short manual list below (abbreviations the dictionaries list, web
vocabulary a web-derived frequency list overrates, explicit words). Run from the repo root on a machine
with the SCOWL word lists (Debian: wamerican, wbritish)."""
import sys

MANUAL = """
per non via mar inc tel est etc min max sub sec mid con ups doc gnu lib cam ref ftp med asp par
ken lbs mph mod rep amp cal rpm lat rev app ion ins opt dos gen sim sol dis foo mas mil pas mpg
sic ids ems bot lea hoc ops hex sup pol mos sac gov tor meg hep sos deb tho emo tam neg qua ism
wen fob ifs aft tic pap ply cox sox chi blvd info misc dept govt corp admin config spec specs
prev href univ intl assn inst approx incl avg qty biz org eds tech demo promo memo
expo cyber nano micro macro meta mega gnome chrome fax char ohm tome hypertext yup yep nope
email login logon username homepage webpage website online offline
inbox popup plugin toolbar ringtone ringtones screensaver screensavers wallpaper wallpapers
webcam webcams sitemap bookmark bookmarks blog blogs wiki forum forums download downloads
upload uploads classifieds
sex sexy sexual sexually porn porno ass asses cum tit tits pee anal nude nudes rape raped slut
sluts whore whores fuck fucked fucking shit bitch bitches dick dicks cock cocks pussy piss pissed gay
gays lesbian lesbians erotic erotica orgasm orgasms penis vagina breast breasts boob boobs
fetish bondage incest nipple nipples bestiality masturbation masturbating ejaculation
""".split()

common = [w.strip() for w in open('internal/prosody/data/commonwords.txt') if w.strip()]
plain = set()
for path in ('/usr/share/dict/american-english', '/usr/share/dict/british-english'):
    for w in open(path, encoding='utf-8', errors='ignore'):
        w = w.strip()
        if w and w == w.lower() and "'" not in w:
            plain.add(w)
manual = set(MANUAL)
out = sorted(w for w in common if w not in plain or w in manual)
sys.stdout.write('\n'.join(out) + '\n')
