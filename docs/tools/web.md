---
title: "Web search and fetch"
weight: 10
description: "Let caretz look things up and read documentation pages."
---

# Web Search and Fetch

With web tools, Caretz can check current documentation, release notes, or an
error message instead of guessing from what the model remembers.

`WebFetch` works without setup. To enable `WebSearch`, you need an API key for
[Brave Search](https://brave.com/search/api/) or [Tavily](https://tavily.com/).
`caretz setup` asks for one after you pick a model, or store it any time:

```sh
caretz auth set search/tavily
caretz -p "read https://go.dev/doc/modules/layout and suggest a layout for this repo"
```

An exported key works too and takes precedence over a stored one:

```sh
export BRAVE_SEARCH_API_KEY=...
caretz -p "find the latest release notes for Go and summarize the changes"
```

When both keys are set, Caretz searches with Brave and falls back to Tavily if
Brave fails, for example when the free monthly quota runs out. A Tavily key also makes
`WebFetch` use Tavily Extract, which returns cleaner text for complex pages.

## What the Tools Do

`WebSearch` returns titles, URLs, and snippets, five results by default and up
to 20. The model can narrow a search by domain, recency (`day`, `week`,
`month`, `year`), or topic such as news.

`WebFetch` reads one `http` or `https` URL and returns its readable content.
It reads up to 1 MiB on direct fetches. The `max_bytes` argument can shorten
the default 20 KiB model preview. Caretz still captures the page and saves
the extracted text when it exceeds the preview budget. Tavily returns Markdown
or text. Without Tavily, or when Tavily fails, Caretz fetches the page itself
and turns HTML into plain text. It doesn't run JavaScript, so a page that
renders in the browser may come back nearly empty.
Direct fetches follow up to five redirects and refuse private, loopback, and
link-local addresses.

Extracted text can lose a page's links. When the model needs them, it can set
`format` to `raw` to get the page source unchanged. Raw fetches always go
directly to the site, even with a Tavily key. HTML often exceeds the preview
budget, so Caretz saves the source to a file the model can search for links:

```sh
caretz -p "fetch the raw page at https://go.dev/doc/ and list the tutorials it links to"
```

## Images, PDFs, and Other Files

Point Caretz at a file on the web and `WebFetch` downloads it for the model to
work with:

```sh
caretz -p "read the paper at https://arxiv.org/pdf/1706.03762 and summarize section 3"
```

| File | How the model reads it |
| --- | --- |
| PNG, JPEG, GIF, WebP | `LocalImage`, when [configured](local-image.md) |
| PDF | Bash, with a tool such as `pdftotext` |
| Word, Excel, PowerPoint, OpenDocument, EPUB | Bash, with a tool such as `pandoc` |
| MP4, WebM, MOV, MP3, M4A, WAV, Ogg | Bash, with a tool such as `ffmpeg` |

Caretz doesn't include the converters, so install the ones you need. Files are
saved with [long tool results](_index.md#open-long-tool-results), up to 25 MiB
each; a larger file is refused. `--incognito` sessions don't download files.
With a Tavily key, Tavily may return a document's text instead of the file;
`format` set to `raw` always gets the file. Links to video pages, such as
YouTube, return the page and not the video.

## Limits and Setup

Both tools run in the Caretz process, not in the Bash sandbox, so
[network rules](../sandboxing/network.md) for commands don't apply to them. To
turn them off, use `--disable-tool WebFetch,WebSearch`. For setup problems, see
[Missing tools and web search](../troubleshooting/tools.md).

## Limit searches per turn

Caretz limits `WebSearch` to 15 searches per turn by default. To set a
different limit for a profile, add this to your config and change `maxPerTurn`.

```json
{
  "profiles": {
    "general": {
      "toolConfig": {
        "webSearch": {
          "maxPerTurn": 15
        }
      }
    }
  }
}
```

Set `maxPerTurn` to `0` for unlimited searches. Each turn starts with a fresh
budget. Each foreground or background subagent run gets its own budget with
the same limit. A failed search uses one search, including when Caretz tries
both Brave and Tavily. Other tools, including `WebFetch`, keep working when
the search budget runs out.
