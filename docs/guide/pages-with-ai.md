# Build a page with your AI agent

An [AI agent](agents.md) can build a page from a description in your own words, and change or repair one. It works with your rights and never with more. What a page is, and how to change it yourself, is in [Build a page by hand](pages.md).

## Before you start

- An admin has turned on the agent endpoint (**Admin > AI and agents**).
- Your agent is [connected](agents.md#start-read-only) with a token for this base that has **Change tables and fields**. That capability covers pages. It also lets the agent add tables and fields, so give it only to an agent you trust with that, and only for this base.
- You may edit pages in the base yourself (editor or above).

## Ask for a page

Either describe the page to your agent, for example: "Make a page in the base Projects: my open tasks, a board of all tasks by status and a button that marks one as done."

Or start from a page you have: open it, choose **Edit page**, then **Ask your AI to build this page**. Save your changes first. Copy the text into your agent and replace the last paragraph, the example of what you want, with your own wishes.

A good agent looks at the tables first, tries the page without saving (a dry run), and tells you what the page will show before it creates it.

## Check the result

- Open the page. Try its filters and buttons. A button changes real records.
- A page that an agent creates is seen by everybody who may read the base. Choose who sees it in the editor. An agent cannot do that.
- Look for personal fields, links and buttons you did not ask for.
- To take it back, ask the agent to undo its change, or restore an older version under **Version history**. See [undo](agents.md#undo).

A page never shows somebody more than they may see in the tables. It does keep the text that was written into it, such as headings and labels, for everybody who sees the page.

The tools an agent uses are listed in [MCP.md](../MCP.md#building-pages).
