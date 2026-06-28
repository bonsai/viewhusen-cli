package main

import (
	"bufio"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	_ "modernc.org/sqlite"
)

type Note struct {
	ID           string
	Content      string
	IsDeleted    bool
	LastModified int64
	CreationTime int64
	Color        string
	ParentId     string
	DecryptedText string
}

func getStickyNotesDBPath() string {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		home, _ := os.UserHomeDir()
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(localAppData,
		"Packages",
		"Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe",
		"LocalState",
		"plum.sqlite",
	)
}

func parseRTFContent(content []byte) string {
	text := string(content)
	
	// Remove \id=... prefixes (custom format, not standard RTF)
	// Pattern: \id=XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX followed by space or newline
	for {
		idx := strings.Index(text, "\\id=")
		if idx == -1 {
			break
		}
		// Find the end of the UUID (36 chars after \id=)
		endIdx := idx + 4 + 36
		if endIdx > len(text) {
			endIdx = len(text)
		}
		// Skip trailing space/newline
		for endIdx < len(text) && (text[endIdx] == ' ' || text[endIdx] == '\n') {
			endIdx++
		}
		text = text[:idx] + text[endIdx:]
	}
	
	// Remove remaining RTF control sequences
	var result strings.Builder
	i := 0
	for i < len(text) {
		ch := text[i]

		if ch == '\\' {
			if i+1 < len(text) {
				next := text[i+1]
				if next == 'u' {
					start := i + 2
					end := start
					for end < len(text) && ((text[end] >= '0' && text[end] <= '9') || (end == start && text[end] == '-')) {
						end++
					}
					if end > start {
						unicodeVal, _ := strconv.Atoi(text[start:end])
						if unicodeVal < 0 {
							unicodeVal += 65536
						}
						result.WriteRune(rune(unicodeVal))
						i = end + 1
						continue
					}
				} else if next == '\'' {
					if i+3 < len(text) {
						hexStr := text[i+2 : i+4]
						if b, err := strconv.ParseUint(hexStr, 16, 8); err == nil {
							result.WriteByte(byte(b))
							i += 4
							continue
						}
					}
				}
			}
			i++
			for i < len(text) && text[i] >= 'a' && text[i] <= 'z' {
				i++
			}
			if i < len(text) && (text[i] == ' ' || text[i] == '-' || (text[i] >= '0' && text[i] <= '9')) {
				for i < len(text) && ((text[i] >= '0' && text[i] <= '9') || text[i] == '-' || text[i] == ' ') {
					i++
				}
			}
			continue
		}

		if ch == '{' || ch == '}' {
			i++
			continue
		}

		result.WriteByte(ch)
		i++
	}

	out := strings.TrimSpace(result.String())
	out = strings.ReplaceAll(out, "\n\n", "\n")
	return out
}

func initDB(dbPath string) (*sql.DB, error) {
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("Sticky Notes database not found at: %s\nMake sure Sticky Notes app has been used at least once", dbPath)
	}

	if isProcessRunning("StickyNotes") {
		fmt.Println("\033[33mWarning: Sticky Notes app is running. This may cause database lock issues.\033[0m")
		fmt.Println("Consider closing Sticky Notes first.")
		fmt.Println()
	}

	db, err := sql.Open("sqlite", dbPath+"?mode=ro")
	if err != nil {
		return nil, err
	}

	return db, nil
}

func isProcessRunning(processName string) bool {
	cmd := exec.Command("tasklist", "/FI", "IMAGENAME eq "+processName+".exe", "/NH")
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(output), processName)
}

func loadNotes(db *sql.DB) ([]Note, error) {
	rows, err := db.Query(`
		SELECT Id, Text, DeletedAt, UpdatedAt, CreatedAt, Theme, ParentId
		FROM Note
		WHERE DeletedAt IS NULL OR DeletedAt = 0
		ORDER BY UpdatedAt DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var notes []Note
	for rows.Next() {
		var note Note
		var text []byte
		var deletedAt, updatedAt, createdAt sql.NullInt64
		var theme, parentId sql.NullString

		err := rows.Scan(
			&note.ID,
			&text,
			&deletedAt,
			&updatedAt,
			&createdAt,
			&theme,
			&parentId,
		)
		if err != nil {
			continue
		}

		note.Content = string(text)
		note.IsDeleted = deletedAt.Valid && deletedAt.Int64 != 0
		note.LastModified = updatedAt.Int64
		note.CreationTime = createdAt.Int64
		note.Color = theme.String
		note.ParentId = parentId.String

		note.DecryptedText = parseRTFContent(text)

		notes = append(notes, note)
	}

	return notes, rows.Err()
}

func showNote(notes []Note, idx int) {
	if len(notes) == 0 {
		fmt.Print("\033[2J\033[H")
		fmt.Println("\n\033[31mNo sticky notes found.\033[0m")
		fmt.Println("\nPress [q] to quit")
		return
	}

	if idx < 0 {
		idx = len(notes) - 1
	}
	if idx >= len(notes) {
		idx = 0
	}

	note := notes[idx]

	fmt.Print("\033[2J\033[H")

	fmt.Printf("\033[33;1m╔════════════════════════════════════════════════════╗\033[0m\n")
	fmt.Printf("\033[33;1m║\033[0m Windows Sticky Note #%-4d                    ║\033[0m\n", idx+1)
	fmt.Printf("\033[33;1m╠════════════════════════════════════════════════════╣\033[0m\n")

	content := note.DecryptedText
	if content == "" {
		content = "[empty content]"
	}

	lines := strings.Split(content, "\n")
	maxWidth := 54
	for _, line := range lines {
		for len(line) > maxWidth {
			fmt.Printf("\033[33;1m║\033[0m %-54s \033[33;1m║\033[0m\n", line[:maxWidth])
			line = line[maxWidth:]
		}
		fmt.Printf("\033[33;1m║\033[0m %-54s \033[33;1m║\033[0m\n", line)
	}

	fmt.Printf("\033[33;1m╚════════════════════════════════════════════════════╝\033[0m\n")
	fmt.Printf("\033[90m  ID: %s\033[0m\n", note.ID[:8])
	if note.Color != "" {
		fmt.Printf("\033[90m  Color: %s\033[0m\n", note.Color)
	}
	fmt.Println()
	fmt.Printf("\033[90m[j] Next | [k] Prev | [l] List | [r] Refresh | [q] Quit\033[0m\n")
}

var currentIndex int

func browseMode(db *sql.DB) error {
	notes, err := loadNotes(db)
	if err != nil {
		return err
	}

	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return fmt.Errorf("failed to set raw mode: %v", err)
	}
	defer term.Restore(int(os.Stdin.Fd()), oldState)

	reader := bufio.NewReader(os.Stdin)

	if len(notes) > 0 {
		showNote(notes, currentIndex)
	} else {
		fmt.Print("\033[2J\033[H")
		fmt.Println("\n\033[31mNo sticky notes found.\033[0m")
		fmt.Println("Press [q] to quit")
	}

	for {
		os.Stdin.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		char, err := reader.ReadByte()
		if err != nil {
			continue
		}

		switch char {
		case 'q', 'Q':
			fmt.Print("\033[2J\033[H")
			fmt.Println("\033[32mGoodbye!\033[0m")
			return nil

		case 'j', 'J':
			currentIndex = (currentIndex + 1) % len(notes)
			showNote(notes, currentIndex)

		case 'k', 'K':
			currentIndex = (currentIndex - 1 + len(notes)) % len(notes)
			showNote(notes, currentIndex)

		case 'l', 'L':
			term.Restore(int(os.Stdin.Fd()), oldState)
			fmt.Print("\033[2J\033[H")
			listNotes(notes)
			fmt.Println("\n\033[90mPress any key to continue...\033[0m")
			reader.ReadByte()
			term.MakeRaw(int(os.Stdin.Fd()))
			showNote(notes, currentIndex)

		case 'r', 'R':
			notes, _ = loadNotes(db)
			currentIndex = 0
			showNote(notes, currentIndex)
		}
	}
}

func listNotes(notes []Note) error {
	if len(notes) == 0 {
		fmt.Println("No sticky notes found.")
		return nil
	}

	fmt.Printf("\n\033[33;1mFound %d Windows sticky note(s):\033[0m\n", len(notes))
	for i, note := range notes {
		preview := note.DecryptedText
		if preview == "" {
			preview = "[empty]"
		}
		if len(preview) > 50 {
			preview = preview[:50] + "..."
		}
		preview = strings.ReplaceAll(preview, "\n", " ")
		fmt.Printf("  \033[36m#%d\033[0m \033[90m(%s)\033[0m: %s\n", i+1, note.ID[:8], preview)
	}
	return nil
}

func exportNotes(db *sql.DB, outputFile string) error {
	notes, err := loadNotes(db)
	if err != nil {
		return err
	}

	f, err := os.Create(outputFile)
	if err != nil {
		return err
	}
	defer f.Close()

	for i, note := range notes {
		fmt.Fprintf(f, "=== Note #%d ===\n", i+1)
		fmt.Fprintf(f, "ID: %s\n", note.ID)
		fmt.Fprintf(f, "Color: %s\n", note.Color)
		fmt.Fprintf(f, "Content:\n%s\n\n", note.DecryptedText)
	}

	fmt.Printf("Exported %d notes to %s\n", len(notes), outputFile)
	return nil
}

func main() {
	dbPath := getStickyNotesDBPath()

	db, err := initDB(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()

	if len(os.Args) < 2 {
		if err := browseMode(db); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	command := os.Args[1]

	switch command {
	case "l":
		notes, err := loadNotes(db)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		listNotes(notes)

	case "e":
		outputFile := "sticky_notes_export.txt"
		if len(os.Args) > 2 {
			outputFile = os.Args[2]
		}
		if err := exportNotes(db, outputFile); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}

	default:
		fmt.Printf("Unknown command: %s\n", command)
		fmt.Println("Usage: viewhusen [l|e] or just 'viewhusen' to browse")
		fmt.Println("  l  - List all sticky notes")
		fmt.Println("  e  - Export notes to text file")
		os.Exit(1)
	}
}
