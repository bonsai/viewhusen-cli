package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Note struct {
	ID           string `json:"id"`
	Content      string `json:"content"`
	IsDeleted    bool   `json:"is_deleted"`
	LastModified int64  `json:"last_modified"`
	CreationTime int64  `json:"creation_time"`
	Color        string `json:"color"`
	ParentId     string `json:"parent_id"`
}

type NoteJSON struct {
	Notes    []Note `json:"notes"`
	LastSync string `json:"last_sync"`
}

const jsonFile = "sticky_notes.json"

func parseRTFContent(content []byte) string {
	text := string(content)
	
	// Remove \id=... prefixes
	for {
		idx := strings.Index(text, "\\id=")
		if idx == -1 {
			break
		}
		endIdx := idx + 4 + 36
		if endIdx > len(text) {
			endIdx = len(text)
		}
		for endIdx < len(text) && (text[endIdx] == ' ' || text[endIdx] == '\n') {
			endIdx++
		}
		text = text[:idx] + text[endIdx:]
	}
	
	return strings.TrimSpace(text)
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

func getJSONPath() string {
	dbDir := filepath.Dir(getStickyNotesDBPath())
	return filepath.Join(dbDir, jsonFile)
}

func initDB(dbPath string) (*sql.DB, error) {
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return nil, fmt.Errorf("Sticky Notes database not found at: %s", dbPath)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}

	return db, nil
}

func loadNotesFromDB(db *sql.DB) ([]Note, error) {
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

		notes = append(notes, note)
	}

	return notes, rows.Err()
}

func exportToJSON(db *sql.DB, jsonPath string) error {
	notes, err := loadNotesFromDB(db)
	if err != nil {
		return err
	}

	noteJSON := NoteJSON{
		Notes:    notes,
		LastSync: time.Now().Format(time.RFC3339),
	}

	data, err := json.MarshalIndent(noteJSON, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(jsonPath, data, 0644)
}

func loadNotesFromJSON(jsonPath string) (*NoteJSON, error) {
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		return nil, err
	}

	var noteJSON NoteJSON
	if err := json.Unmarshal(data, &noteJSON); err != nil {
		return nil, err
	}

	return &noteJSON, nil
}

func addNoteToJSON(jsonPath string, content string) error {
	noteJSON, err := loadNotesFromJSON(jsonPath)
	if err != nil {
		return err
	}

	// Generate new ID
	newID := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		time.Now().UnixNano()%0xffffffff,
		time.Now().UnixNano()%0xffff,
		time.Now().UnixNano()%0xffff,
		time.Now().UnixNano()%0xffff,
		time.Now().UnixNano()%0xffffffffffff,
	)

	newNote := Note{
		ID:           newID,
		Content:      content,
		IsDeleted:    false,
		LastModified: time.Now().UnixNano() / 1000000,
		CreationTime: time.Now().UnixNano() / 1000000,
		Color:        "",
		ParentId:     "",
	}

	noteJSON.Notes = append([]Note{newNote}, noteJSON.Notes...)
	noteJSON.LastSync = time.Now().Format(time.RFC3339)

	data, err := json.MarshalIndent(noteJSON, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(jsonPath, data, 0644)
}

func importFromJSON(db *sql.DB, jsonPath string) error {
	noteJSON, err := loadNotesFromJSON(jsonPath)
	if err != nil {
		return err
	}

	for _, note := range noteJSON.Notes {
		_, err := db.Exec(`
			INSERT OR REPLACE INTO Note (Id, Text, DeletedAt, UpdatedAt, CreatedAt, Theme, ParentId)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, note.ID, note.Content,
			noteToDeletedAt(note.IsDeleted),
			note.LastModified,
			note.CreationTime,
			note.Color,
			note.ParentId)
		if err != nil {
			return err
		}
	}

	return nil
}

func noteToDeletedAt(isDeleted bool) int64 {
	if isDeleted {
		return time.Now().UnixNano() / 1000000
	}
	return 0
}

func addNote() (string, error) {
	fmt.Print("\033[2J\033[H")
	fmt.Println("\033[32m--- Add New Sticky Note ---\033[0m")
	fmt.Println("Enter your note (press Enter twice to save):")

	reader := bufio.NewReader(os.Stdin)
	var lines []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		lines = append(lines, line)
	}

	content := strings.Join(lines, "\n")
	if content == "" {
		fmt.Println("Empty note, not saved.")
		time.Sleep(500 * time.Millisecond)
		return "", nil
	}

	return content, nil
}

func main() {
	dbPath := getStickyNotesDBPath()
	jsonPath := getJSONPath()

	db, err := initDB(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()

	if len(os.Args) < 2 {
		// Default: sync DB to JSON
		fmt.Println("\033[33mSyncing Sticky Notes DB to JSON...\033[0m")
		if err := exportToJSON(db, jsonPath); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("\033[32mSync complete!\033[0m")
		fmt.Printf("JSON file: %s\n", jsonPath)
		return
	}

	command := os.Args[1]

	switch command {
	case "n":
		// Add new note to JSON
		content, err := addNote()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		if content == "" {
			return
		}

		if _, err := os.Stat(jsonPath); os.IsNotExist(err) {
			fmt.Println("\033[33mJSON file not found. Creating from DB first...\033[0m")
			if err := exportToJSON(db, jsonPath); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
		}

		if err := addNoteToJSON(jsonPath, content); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("\033[32mNote added to JSON!\033[0m")
		fmt.Println("Run 'writehusen sync' to sync to Sticky Notes DB")

	case "sync":
		// Sync JSON to DB
		fmt.Println("\033[33mImporting notes from JSON to DB...\033[0m")
		if err := importFromJSON(db, jsonPath); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("\033[32mSync complete!\033[0m")

	case "export":
		// Export DB to JSON
		fmt.Println("\033[33mExporting DB to JSON...\033[0m")
		if err := exportToJSON(db, jsonPath); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("\033[32mExport complete!\033[0m")
		fmt.Printf("JSON file: %s\n", jsonPath)

	case "l":
		// List notes from JSON
		noteJSON, err := loadNotesFromJSON(jsonPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("\n\033[33;1mFound %d note(s) in JSON:\033[0m\n", len(noteJSON.Notes))
		for i, note := range noteJSON.Notes {
			// Parse RTF content for display
			preview := parseRTFContent([]byte(note.Content))
			if len(preview) > 50 {
				preview = preview[:50] + "..."
			}
			preview = strings.ReplaceAll(preview, "\n", " ")
			fmt.Printf("  \033[36m#%d\033[0m \033[90m(%s)\033[0m: %s\n", i+1, note.ID[:8], preview)
		}

	default:
		fmt.Printf("Unknown command: %s\n", command)
		fmt.Println("Usage: writehusen [n|sync|export|l]")
		fmt.Println("  n      - Add new note to JSON (interactive)")
		fmt.Println("  sync   - Import JSON notes to Sticky Notes DB")
		fmt.Println("  export - Export DB notes to JSON")
		fmt.Println("  l      - List notes from JSON")
		fmt.Println("  (no args) - Sync DB to JSON")
		os.Exit(1)
	}
}
