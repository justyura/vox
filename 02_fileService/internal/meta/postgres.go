package meta

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/justyura/vox/02_fileService/internal/model"
)

type Postgres struct {
	conn *pgxpool.Pool
}

func NewPostgres(ctx context.Context, databaseURL string) (*Postgres, error) {
	conn, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	return &Postgres{conn: conn}, nil
}

func (p *Postgres) Create(ctx context.Context, f *model.File) error {
	_, err := p.conn.Exec(ctx, "INSERT INTO files (file_id, owner, filename, status) VALUES ($1, $2, $3, 'pending')", f.FileID, f.Owner, f.FileName)
	return err
}

// ReserveSegment 只允许同一用户为同一待上传切片重新签名。
func (p *Postgres) ReserveSegment(ctx context.Context, f *model.File) error {
	result, err := p.conn.Exec(ctx, `INSERT INTO files (file_id, owner, filename, status)
		VALUES ($1, $2, $3, 'pending') ON CONFLICT (file_id) DO NOTHING`, f.FileID, f.Owner, f.FileName)
	if err != nil || result.RowsAffected() == 1 {
		return err
	}
	existing, err := p.Get(ctx, f.FileID)
	if err != nil {
		return err
	}
	if existing.Owner != f.Owner || existing.FileName != f.FileName || existing.Status != "pending" {
		return model.ErrSegmentConflict
	}
	return nil
}

func (p *Postgres) MarkReady(ctx context.Context, fileID string, size int64) error {
	_, err := p.conn.Exec(ctx, "UPDATE files SET status = 'ready', size = $2 WHERE file_id = $1", fileID, size)
	return err
}

func (p *Postgres) List(ctx context.Context, owner uuid.UUID) ([]model.File, error) {
	rows, err := p.conn.Query(ctx, "SELECT file_id, owner, filename, status, size, created_at FROM files WHERE owner=$1", owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	files := make([]model.File, 0)
	for rows.Next() {
		var f model.File
		if err := rows.Scan(&f.FileID, &f.Owner, &f.FileName, &f.Status, &f.Size, &f.CreatedAt); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

func (p *Postgres) Get(ctx context.Context, fileID uuid.UUID) (model.File, error) {
	var f model.File
	err := p.conn.QueryRow(ctx, "SELECT file_id, owner, filename, status, size, created_at FROM files WHERE file_id=$1", fileID).Scan(&f.FileID, &f.Owner, &f.FileName, &f.Status, &f.Size, &f.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.File{}, model.ErrNotFound
	}

	return f, err
}

func (p *Postgres) Delete(ctx context.Context, fileID uuid.UUID) error {
	_, err := p.conn.Exec(ctx, "DELETE FROM files WHERE file_id = $1", fileID)
	return err
}
