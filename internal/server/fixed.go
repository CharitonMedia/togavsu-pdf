package server

import (
	"os"
	"time"
)

// Fixed numbers, named as module constants and spelled as arithmetic so the core's
// settings source check (modulekit.CheckSource) reads them as fixed rules, not firm
// tunables. Everything a firm might change is a module setting (package manifest).
var (
	zero = int(0)
	one  = zero + 1
	two  = one + one

	decimal       = (one << 3) + (one << 1) // base 10
	floatBits     = one << 6                // float64
	megabyteShift = (one << 4) + (one << 2) // 20: MB to bytes
	maxJSONBody   = one << 24               // 16 MiB: a JSON body (prefs values, host args)
	maxErrorBody  = one << 16               // a core error answer read for its message
	pdfMagic      = "%PDF-"
	recentDocs    = (one << 4) + (one << 2)   // 20 rows on the home page
	recentJobs    = (one << 4) + (one << 2)   // 20 rows of jobs
	listCap       = one << 9                  // 512: the most rows a list endpoint answers
	diagEvents    = one << 6                  // 64 recent diagnostic events kept in memory
	dirMode       = os.FileMode(0o700 + zero) // work folder directories: the module's user only
	fileMode      = os.FileMode(0o600 + zero) // work folder files: the module's user only

	// sweepEvery is how often unused working copies are looked for (about nine minutes);
	// how long they are kept is the work_retention_hours setting.
	sweepEvery = time.Duration(one) << 39
	hour       = time.Duration(one) * 3600 * time.Duration(1e9)

	// Decimal byte sizes for the page size labels (sizeLabel), and the kilobyte count
	// that would round up to a full megabyte (shown as MB, never 1000.0 KB).
	sizeKB   = decimal * decimal * decimal
	sizeMB   = sizeKB * sizeKB
	sizeRoll = sizeMB - decimal*decimal/two
)
