package views

const (
	btnBase        = "inline-flex items-center rounded-md px-3 py-1.5 text-sm font-medium disabled:cursor-not-allowed disabled:opacity-50"
	btnPrimary     = btnBase + " bg-zinc-900 text-white hover:bg-zinc-700 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-300"
	btnSecondary   = btnBase + " border border-zinc-300 bg-white hover:bg-zinc-100 dark:border-zinc-700 dark:bg-zinc-900 dark:hover:bg-zinc-800"
	btnDanger      = btnBase + " bg-red-600 text-white hover:bg-red-500"
	btnSmall       = "rounded border border-zinc-300 px-2 py-0.5 text-xs hover:bg-zinc-100 dark:border-zinc-700 dark:hover:bg-zinc-800"
	btnSmallDanger = "rounded border border-red-300 px-2 py-0.5 text-xs text-red-700 hover:bg-red-50 dark:border-red-800 dark:text-red-300 dark:hover:bg-red-950"
	inputClass     = "rounded-md border border-zinc-300 bg-white px-2 py-1.5 text-sm dark:border-zinc-700 dark:bg-zinc-900"
	cardClass      = "rounded-lg border border-zinc-200 bg-white p-3 text-left ring-zinc-900 hover:border-zinc-400 dark:border-zinc-800 dark:bg-zinc-900 dark:ring-zinc-100"
)
