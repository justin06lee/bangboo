package tools

// Instructions is what an MCP client is told about bangboo as a whole, once,
// when it connects. The tool descriptions say the rest.
const Instructions = `bangboo gives you computers: desks, small Linux VMs with a real screen, a browser (Chromium), a terminal and a filesystem, running on hollow hosts the user owns.

How to work:
1. desk_new starts a desk (about 20 seconds) and makes it the current desk; every other tool acts on the current desk unless you pass desk. Give it a name when the user might want to come back to it: desk_new with an existing name reattaches instead of starting another.
2. For web pages, prefer the browser tools: browser_open and browser_read return the page as text with numbered elements, and browser_click / browser_type act on those numbers. It is faster, cheaper and more reliable than screenshots.
3. For anything visual, or any app that is not a web page, use the computer tool: it answers every action with a fresh screenshot. Coordinates are pixels in the screenshots it returns.
4. For work a command line does better — installing things, files, scripts, downloads — use shell.
5. When you are done, desk_close the desk unless the user wants it kept. Desks hold memory on someone's machine.
6. To log in, never ask the user for a password: the secrets tool lists the credentials they have stored, and you type placeholders such as {{github.username}}, {{github}} (the password) and {{github.totp}} (the current 2FA code) with browser_type or the computer tool. The host fills them in and they never reach you; a secret bound to a site is refused anywhere else.
7. When a step needs the user — a CAPTCHA, a code sent to their phone, a payment to confirm, a login with no stored secret — give them the link from desk_view. They can watch and take the desk over; while they have it, your actions wait, and screenshots and reads still work, so look again until they hand it back.

8. The user may share their own desktop with you (host "local" in hosts and desk_list; desk_new host=local attaches it). That is their real machine, not a VM: be careful, leave alone what you did not open, and expect the browser tools, recording and secret placeholders not to work there. If they take it over, wait.

Keys use xdotool names: Return, Tab, Escape, BackSpace, Delete, Page_Down, ctrl+l, ctrl+shift+t, alt+F4, super (the Command key on a Mac).`

var all = []Tool{
	{
		Name:  "hosts",
		Title: "Hosts",
		Description: "The hollow hosts desks can run on: whether each answers, its free memory, its desks, and whether its images are built. " +
			"Use it to choose a host for desk_new, or to find out why a desk cannot start.",
		InputSchema: obj(map[string]any{}),
		Annotations: map[string]any{"readOnlyHint": true},
		run:         runHosts,
	},
	{
		Name:  "desk_new",
		Title: "New desk",
		Description: "Start a desk — a Linux VM with a 1280x800 screen, Chromium, a terminal, python3 and git — wait until it can be driven, and make it the current desk. " +
			"Answers with its first screenshot. If a desk with the given name is already running anywhere, it is reattached instead. " +
			"The host is picked automatically (the one with most free memory) unless you name one. host=local is different: it attaches the user's own desktop instead of starting anything, and only works while they have shared it.",
		InputSchema: obj(map[string]any{
			"name":   str("A name to find this desk by later, e.g. \"research\". Optional; reusing a running desk's name reattaches to it."),
			"host":   str("Which host to start it on (see hosts). Optional. \"local\" is the user's own desktop, if they have shared it."),
			"os":     str("Guest OS. Only \"linux\" for now."),
			"mem_mb": num("Memory in MB (default 768; 512 is plenty without a browser, 1536+ for heavy web apps)."),
			"cpus":   num("Virtual CPUs (default 2)."),
			"width":  num("Screen width in pixels (default 1280)."),
			"height": num("Screen height in pixels (default 800)."),
		}),
		run: runDeskNew,
	},
	{
		Name:        "desk_list",
		Title:       "List desks",
		Description: "Every running desk on every host, with its state, size and how long it has been idle. The current desk is marked.",
		InputSchema: obj(map[string]any{}),
		Annotations: map[string]any{"readOnlyHint": true},
		run:         runDeskList,
	},
	{
		Name:        "desk_use",
		Title:       "Switch desk",
		Description: "Make another running desk the current one, and see its screen.",
		InputSchema: obj(map[string]any{"desk": str("host/id from desk_list, or the desk's name.")}, "desk"),
		run:         runDeskUse,
	},
	{
		Name:        "desk_close",
		Title:       "Close desk",
		Description: "Stop a desk and delete everything on it. Do this when finished unless the user wants the desk kept. Download anything worth keeping first.",
		InputSchema: obj(map[string]any{"desk": deskArg}),
		Annotations: map[string]any{"destructiveHint": true},
		run:         runDeskClose,
	},
	{
		Name:  "secrets",
		Title: "Stored secrets",
		Description: "The credentials the user has stored on each host, by name: which account, which fields, and which sites each may be typed into. Never their values — you type placeholders instead " +
			"({{name}} for the password, {{name.username}}, {{name.totp}} for the current 2FA code, {{name.FIELD}}) and the host fills them in. Check here before asking the user for a login.",
		InputSchema: obj(map[string]any{}),
		Annotations: map[string]any{"readOnlyHint": true},
		run:         runSecrets,
	},
	{
		Name:  "desk_view",
		Title: "Live view link",
		Description: "A link for the user to watch a desk live in their browser and take it over with their own mouse and keyboard. Give it to them when a step needs a person — a CAPTCHA, a code on their phone, " +
			"a payment to confirm, a login with no stored secret — or when they want to watch. While they have the desk your actions on it are refused until they hand it back; screenshots and reads still work, so wait and look. " +
			"The link opens once, within 15 minutes, on a machine that reaches the host. With all set, it shows every desk on the host.",
		InputSchema: obj(map[string]any{
			"desk": deskArg,
			"all":  flag("Link to every desk on the host instead of one."),
		}),
		Annotations: map[string]any{"readOnlyHint": true},
		run:         runDeskView,
	},
	{
		Name:  "computer",
		Title: "Use the screen",
		Description: "See and drive the desk's screen with the mouse and keyboard. Every action except cursor_position answers with a screenshot taken once the screen has settled, so you see its effect straight away. " +
			"Coordinates are pixels in these screenshots. Actions: screenshot; left_click, right_click, middle_click, double_click, triple_click (at coordinate, or where the pointer is; text holds modifiers such as shift); " +
			"mouse_move; left_click_drag (start_coordinate to coordinate); left_mouse_down / left_mouse_up; scroll (scroll_direction, scroll_amount, at coordinate); type (text, which may hold secret placeholders like {{github}}); key (text, xdotool names like Return or ctrl+l); " +
			"hold_key (text, duration); wait (duration seconds, then a screenshot); zoom (region [x1,y1,x2,y2], a magnified picture for small text — its coordinates are not clickable); cursor_position. " +
			"Click the middle of what you want. Before typing, click the field so it has focus. For web pages the browser tools are usually better.",
		InputSchema: computerSchema,
		run:         runComputer,
	},
	{
		Name:  "browser_open",
		Title: "Open a page",
		Description: "Open a URL in the desk's Chromium (starting it if needed) and return the page as text: its title, address, visible text, and a numbered list of the links, buttons and fields on it. " +
			"Act on the numbers with browser_click and browser_type. The page is also on the screen, for the computer tool.",
		InputSchema: obj(map[string]any{
			"url":        str("The address. \"example.com\" is taken as https://example.com."),
			"new_tab":    flag("Open in a new tab instead of the current one."),
			"screenshot": flag("Also return a screenshot."),
			"desk":       deskArg,
		}, "url"),
		run: runBrowserOpen,
	},
	{
		Name:  "browser_read",
		Title: "Read the page",
		Description: "The page currently on screen, as text with numbered elements — after scrolling, waiting, or anything done with the computer tool. " +
			"Long pages come in windows of max_chars; the answer says the offset to ask for next. Element numbers from an older read are replaced by this one's.",
		InputSchema: obj(map[string]any{
			"offset":     num("Start this many characters into the page text (default 0)."),
			"max_chars":  num("How much text (default 6000)."),
			"screenshot": flag("Also return a screenshot."),
			"desk":       deskArg,
		}),
		Annotations: map[string]any{"readOnlyHint": true},
		run:         runBrowserRead,
	},
	{
		Name:  "browser_click",
		Title: "Click an element",
		Description: "Click a numbered element from the last browser_open or browser_read. It is scrolled into view and clicked as a real mouse click. " +
			"Answers with the page afterwards, renumbered.",
		InputSchema: obj(map[string]any{
			"index":      num("The element's number."),
			"screenshot": flag("Also return a screenshot."),
			"desk":       deskArg,
		}, "index"),
		run: runBrowserClick,
	},
	{
		Name:  "browser_type",
		Title: "Type into a field",
		Description: "Click a numbered field from the last read and type into it — replacing what is there unless clear is false — then press Enter if submit is true. " +
			"For logins, type placeholders from the secrets tool — {{name.username}}, {{name}} for the password, {{name.totp}} for the current code — and the host fills them in without you ever seeing them. " +
			"Answers with the page afterwards, renumbered.",
		InputSchema: obj(map[string]any{
			"index":      num("The field's number."),
			"text":       str("What to type. {{name}}, {{name.username}}, {{name.totp}} and {{name.FIELD}} are filled in from the user's stored secrets; \\{{ types the braces themselves."),
			"clear":      flag("Replace the field's current contents (default true)."),
			"submit":     flag("Press Enter afterwards, e.g. to search or log in (default false)."),
			"screenshot": flag("Also return a screenshot."),
			"desk":       deskArg,
		}, "index", "text"),
		run: runBrowserType,
	},
	{
		Name:  "browser_eval",
		Title: "Run JavaScript",
		Description: "Evaluate a JavaScript expression in the page on screen and return its value as JSON. Promises are awaited. " +
			"Good for pulling structured data out of a page: e.g. [...document.querySelectorAll('table tr')].map(r => r.innerText).",
		InputSchema: obj(map[string]any{
			"js":   str("The expression."),
			"desk": deskArg,
		}, "js"),
		run: runBrowserEval,
	},
	{
		Name:  "shell",
		Title: "Run a command",
		Description: "Run a shell command on the desk as its user (bot, with passwordless sudo; the package manager is apk; on the user's own desktop it is them, in their home directory) and return exit status, stdout and stderr. " +
			"The display is set, so a GUI program appears on the screen — start those with background: true. Waits up to timeout_s (default 60, at most 600). " +
			"Secrets stored for anywhere (API tokens) can be used as placeholders, e.g. curl -H 'Authorization: Bearer {{github-api.token}}'; site-bound logins cannot go into commands. Secret values in the output come back as their placeholders.",
		InputSchema: obj(map[string]any{
			"command":    str("A command line for /bin/sh."),
			"timeout_s":  num("Seconds to wait before killing it (default 60)."),
			"background": flag("Start it and return at once, for servers and GUI programs."),
			"cwd":        str("Working directory (default the home directory, /home/bot)."),
			"desk":       deskArg,
		}, "command"),
		run: runShell,
	},
	{
		Name:        "file_read",
		Title:       "Read a file",
		Description: "Read a text file on the desk, a page of lines at a time; images (png, jpg, gif, webp) come back as pictures. Relative paths are under /home/bot.",
		InputSchema: obj(map[string]any{
			"path":   str("The file."),
			"offset": num("First line, counting from 0 (default 0)."),
			"limit":  num("How many lines (default 2000)."),
			"desk":   deskArg,
		}, "path"),
		Annotations: map[string]any{"readOnlyHint": true},
		run:         runFileRead,
	},
	{
		Name:        "file_write",
		Title:       "Write a file",
		Description: "Write text to a file on the desk, creating directories as needed and replacing the file if it exists. Relative paths are under /home/bot.",
		InputSchema: obj(map[string]any{
			"path":    str("The file."),
			"content": str("Its new contents."),
			"desk":    deskArg,
		}, "path", "content"),
		run: runFileWrite,
	},
	{
		Name:        "file_upload",
		Title:       "Copy a file to the desk",
		Description: "Copy a file from the machine you are running on onto the desk.",
		InputSchema: obj(map[string]any{
			"local_path": str("The file on this machine."),
			"path":       str("Where to put it on the desk (default: its name, in /home/bot)."),
			"desk":       deskArg,
		}, "local_path"),
		run: runFileUpload,
	},
	{
		Name:        "file_download",
		Title:       "Copy a file from the desk",
		Description: "Copy a file from the desk to the machine you are running on — anything a program on the desk made or downloaded. Answers with the local path.",
		InputSchema: obj(map[string]any{
			"path":       str("The file on the desk. Browser downloads land in /home/bot/Downloads."),
			"local_path": str("Where to save it here (default: a temporary directory, reported back)."),
			"desk":       deskArg,
		}, "path"),
		run: runFileDownload,
	},
	{
		Name:        "windows",
		Title:       "Windows",
		Description: "List the desk's open windows with their titles, positions and which has focus; or bring one to the front (activate) or close it politely (close) by its id.",
		InputSchema: obj(map[string]any{
			"activate": str("A window id to bring to the front and focus."),
			"close":    str("A window id to close, as its close button would."),
			"desk":     deskArg,
		}),
		run: runWindows,
	},
	{
		Name:        "clipboard",
		Title:       "Clipboard",
		Description: "Read the desk's clipboard, or, given text, set it — for pasting long text with ctrl+v, or reading what an app copied.",
		InputSchema: obj(map[string]any{
			"text": str("Text to put on the clipboard. Leave out to read it."),
			"desk": deskArg,
		}),
		run: runClipboard,
	},
	{
		Name:        "record_start",
		Title:       "Start recording",
		Description: "Start recording the desk's screen to video, e.g. to show the user what you did.",
		InputSchema: obj(map[string]any{
			"fps":  num("Frames per second (default 10)."),
			"desk": deskArg,
		}),
		run: runRecordStart,
	},
	{
		Name:        "record_stop",
		Title:       "Stop recording",
		Description: "Stop recording and save the video (H.264 MP4) on the machine you are running on. Answers with its path.",
		InputSchema: obj(map[string]any{
			"local_path": str("Where to save it (default: a temporary directory, reported back)."),
			"desk":       deskArg,
		}),
		run: runRecordStop,
	},
}
