package main

import (
	"strings"
	"testing"
)

// A simplecast-style feed (RSS <link> elements): every item must come through (2026-12-05).
func TestParseFeedWithLinks(t *testing.T) {
	x := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:googleplay="http://www.google.com/schemas/play-podcasts/1.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd" xmlns:podcast="https://podcastindex.org/namespace/1.0">
<channel><atom:link href="https://feeds.simplecast.com/x" rel="self" title="MP3 Audio" type="application/atom+xml"/>
<atom:link href="https://simplecast.superfeedr.com" rel="hub" xmlns="http://www.w3.org/2005/Atom"/>
<generator>https://simplecast.com</generator><title>Show</title><description>d</description><copyright>c</copyright><language>en</language><pubDate>Mon, 01 Dec 2025 08:00:00 +0000</pubDate><lastBuildDate>Mon, 01 Dec 2025 08:00:00 +0000</lastBuildDate>
<image><link>https://x.com</link><title>Show</title><url>https://img/a.jpg</url></image><link>https://x.com</link>
<itunes:type>episodic</itunes:type><itunes:summary>s</itunes:summary><itunes:author>A</itunes:author><itunes:explicit>false</itunes:explicit><itunes:image href="https://img/a.jpg"/><itunes:new-feed-url>https://feeds.simplecast.com/x</itunes:new-feed-url><itunes:keywords>a</itunes:keywords><itunes:owner><itunes:name>A</itunes:name><itunes:email>a@b</itunes:email></itunes:owner><itunes:category text="Society &amp; Culture"/>
<item><guid isPermaLink="false">abc</guid><title>Ep 1</title><description><![CDATA[<p>hi</p>]]></description><pubDate>Mon, 01 Dec 2025 08:00:00 +0000</pubDate><author>a@b</author><link>https://x.com/1</link><content:encoded><![CDATA[<p>hi</p>]]></content:encoded><enclosure length="123" type="audio/mpeg" url="https://cdn/1.mp3"/><itunes:title>Ep 1</itunes:title><itunes:author>A</itunes:author><itunes:image href="https://img/1.jpg"/><itunes:duration>01:02:03</itunes:duration><itunes:summary>s</itunes:summary><itunes:explicit>false</itunes:explicit><itunes:episodeType>full</itunes:episodeType></item>
<item><guid isPermaLink="false">def</guid><title>Ep 2</title><link>https://x.com/2</link><enclosure length="1" type="audio/mpeg" url="https://cdn/2.mp3"/></item>
</channel></rss>`
	s, eps, err := parseFeed(strings.NewReader(x), "f")
	if err != nil || len(eps) != 2 || s.Author != "A" || s.Art != "https://img/a.jpg" || eps[0].Duration != 3723 {
		t.Fatalf("show %+v, %d episodes, err %v", s, len(eps), err)
	}
}
