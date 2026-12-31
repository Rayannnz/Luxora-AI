package conversations

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"luxora/backend/internal/gmail"
	"luxora/backend/internal/secrets"
)

// The files a person attached to the one new conversation wait in new_thread_files, encrypted,
// until its draft exists. Nothing here deletes them: the database does, in the transaction that
// ends the request (migration 0870).

// fileBinding ties a file to its firm, its matter and its place among the files.
func fileBinding(firmID, matterID string, position int) string {
	return fmt.Sprintf("firm:%s:matter:%s:new_thread_file:%d", firmID, matterID, position)
}

// SaveFiles keeps the files of a request for the job that creates its draft. The request must
// be saved already, in the same transaction.
func SaveFiles(ctx context.Context, tx pgx.Tx, box *secrets.Box, firmID, matterID string, files []gmail.File) error {
	for i, file := range files {
		sealed, err := box.Seal(file.Content, fileBinding(firmID, matterID, i+1))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			insert into new_thread_files (firm_id, matter_id, position, name, content_type, size_bytes, content_encrypted)
			values (current_firm(), $1, $2, $3, $4, $5, $6)`,
			matterID, i+1, file.Name, file.ContentType, len(file.Content), sealed); err != nil {
			return fmt.Errorf("conversations: %w", err)
		}
	}
	return nil
}

func loadFiles(ctx context.Context, tx pgx.Tx, box *secrets.Box, firmID, matterID string) ([]gmail.File, error) {
	type row struct {
		Position   int
		Name, Type string
		Sealed     []byte
	}
	rows, err := tx.Query(ctx, "select position, name, content_type, content_encrypted from new_thread_files where matter_id = $1 order by position", matterID)
	if err != nil {
		return nil, err
	}
	kept, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return nil, err
	}
	var files []gmail.File
	for _, f := range kept {
		content, err := box.Open(f.Sealed, fileBinding(firmID, matterID, f.Position))
		if err != nil {
			return nil, errors.New("conversations: a waiting file cannot be read with this installation's secret key")
		}
		files = append(files, gmail.File{Name: f.Name, ContentType: f.Type, Content: content})
	}
	return files, nil
}
