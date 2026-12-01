package store

import (
	"database/sql"
	"time"

	"vigil/internal/models"
)

// ---- Container targets ----

// ListContainerTargets 返回全部容器目标，按名称排序。
func (s *Store) ListContainerTargets() ([]models.ContainerTarget, error) {
	rows, err := s.db.Query(`SELECT name, mode, created_at, updated_at FROM container_targets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.ContainerTarget
	for rows.Next() {
		var (
			name, mode, createdAt, updatedAt string
		)
		if err := rows.Scan(&name, &mode, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		out = append(out, models.ContainerTarget{
			Name:      name,
			Mode:      models.ContainerMode(mode),
			CreatedAt: parseTime(createdAt).UTC(),
			UpdatedAt: parseTime(updatedAt).UTC(),
		})
	}
	return out, rows.Err()
}

// ReplaceContainerTargets 整体替换目标列表；已有目标的 created_at 保留，
// 便于页面区分「新加入」与「改了模式」。
func (s *Store) ReplaceContainerTargets(targets []models.ContainerTarget) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	created := map[string]string{}
	rows, err := tx.Query(`SELECT name, created_at FROM container_targets`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name, at string
		if err := rows.Scan(&name, &at); err != nil {
			rows.Close()
			return err
		}
		created[name] = at
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM container_targets`); err != nil {
		return err
	}
	now := nowStr()
	for _, t := range targets {
		createdAt, ok := created[t.Name]
		if !ok {
			createdAt = now
		}
		mode := t.Mode
		if mode == "" {
			mode = models.ContainerModeNotify
		}
		if _, err := tx.Exec(
			`INSERT INTO container_targets (name, mode, created_at, updated_at) VALUES (?,?,?,?)`,
			t.Name, string(mode), createdAt, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- Container update history ----

const containerUpdateColumns = `id, container_name, image_ref, old_digest, new_digest,
	old_image_id, new_image_id, status, error, started_at, finished_at`

type containerUpdateScanner interface {
	Scan(dest ...any) error
}

// CreateContainerUpdate 插入一条 running 记录并返回自增 ID。
func (s *Store) CreateContainerUpdate(u *models.ContainerUpdate) (int64, error) {
	if u.StartedAt.IsZero() {
		u.StartedAt = time.Now().UTC()
	}
	res, err := s.db.Exec(
		`INSERT INTO container_updates
		 (container_name,image_ref,old_digest,new_digest,old_image_id,new_image_id,status,error,started_at,finished_at)
		 VALUES (?,?,?,?,?,?,?,?,?,NULL)`,
		u.ContainerName, u.ImageRef, u.OldDigest, u.NewDigest,
		u.OldImageID, u.NewImageID, string(u.Status), u.Error, u.StartedAt.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FinishContainerUpdate 结束一条记录；newDigest/newImageID 非空时覆盖，
// 空值保留创建时的值（失败可能发生在拉取前，没有新镜像）。
func (s *Store) FinishContainerUpdate(id int64, status models.ContainerUpdateStatus, errMsg, newDigest, newImageID string) error {
	_, err := s.db.Exec(
		`UPDATE container_updates SET
		   status=?,
		   error=?,
		   new_digest=COALESCE(NULLIF(?,''), new_digest),
		   new_image_id=COALESCE(NULLIF(?,''), new_image_id),
		   finished_at=?
		 WHERE id=?`,
		string(status), errMsg, newDigest, newImageID, nowStr(), id)
	return err
}

// HasRunningContainerUpdate 报告某容器是否有一条未完成的更新记录。
// 启动对账只在这种「进程在更新中途退出」的情形下才介入，避免误删用户容器。
func (s *Store) HasRunningContainerUpdate(name string) (bool, error) {
	var n int
	if err := s.db.QueryRow(
		`SELECT COUNT(1) FROM container_updates WHERE container_name = ? AND status = ?`,
		name, string(models.ContainerUpdateRunning)).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// FinishRunningContainerUpdates 结束某容器所有未完成的更新记录，
// 供启动对账在恢复旧容器后收尾，避免历史里留下永远「更新中」的行。
func (s *Store) FinishRunningContainerUpdates(name string, status models.ContainerUpdateStatus, errMsg string) (int64, error) {
	res, err := s.db.Exec(
		`UPDATE container_updates SET status=?, error=?, finished_at=?
		 WHERE container_name=? AND status=?`,
		string(status), errMsg, nowStr(), name, string(models.ContainerUpdateRunning))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// FailStaleContainerUpdates 把超过 olderThan 仍卡在 running 的记录标记为失败：
// 进程在更新中途退出后，历史里不会永久留下「更新中」。
func (s *Store) FailStaleContainerUpdates(olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan).UTC().Format(time.RFC3339)
	res, err := s.db.Exec(
		`UPDATE container_updates
		 SET status=?, error=?, finished_at=?
		 WHERE status=? AND started_at < ?`,
		string(models.ContainerUpdateFailed), "Vigil 重启导致更新中断", nowStr(),
		string(models.ContainerUpdateRunning), cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListContainerUpdates 按时间倒序返回更新记录。
func (s *Store) ListContainerUpdates(limit int) ([]models.ContainerUpdate, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+containerUpdateColumns+`
		FROM container_updates ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.ContainerUpdate
	for rows.Next() {
		u, err := scanContainerUpdate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// LatestContainerUpdateByName 返回每个容器最近一次更新记录，供列表页合并展示。
func (s *Store) LatestContainerUpdateByName() (map[string]models.ContainerUpdate, error) {
	rows, err := s.db.Query(`SELECT c.id, c.container_name, c.image_ref, c.old_digest, c.new_digest,
		c.old_image_id, c.new_image_id, c.status, c.error, c.started_at, c.finished_at
		FROM container_updates c
		JOIN (SELECT container_name, MAX(id) AS max_id FROM container_updates GROUP BY container_name) m
		  ON c.id = m.max_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]models.ContainerUpdate{}
	for rows.Next() {
		u, err := scanContainerUpdate(rows)
		if err != nil {
			return nil, err
		}
		out[u.ContainerName] = *u
	}
	return out, rows.Err()
}

// TrimContainerUpdates 只保留最近 keep 条记录。
func (s *Store) TrimContainerUpdates(keep int) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	res, err := s.db.Exec(
		`DELETE FROM container_updates WHERE id < (
		   SELECT id FROM container_updates ORDER BY id DESC LIMIT 1 OFFSET ?
		 )`, keep-1)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanContainerUpdate(sc containerUpdateScanner) (*models.ContainerUpdate, error) {
	var (
		id                                           int64
		name, status, startedAt                      string
		imageRef, oldDigest, newDigest, oldID, newID sql.NullString
		errMsg, finishedAt                           sql.NullString
	)
	if err := sc.Scan(&id, &name, &imageRef, &oldDigest, &newDigest,
		&oldID, &newID, &status, &errMsg, &startedAt, &finishedAt); err != nil {
		return nil, err
	}
	return &models.ContainerUpdate{
		ID:            id,
		ContainerName: name,
		ImageRef:      ns(imageRef),
		OldDigest:     ns(oldDigest),
		NewDigest:     ns(newDigest),
		OldImageID:    ns(oldID),
		NewImageID:    ns(newID),
		Status:        models.ContainerUpdateStatus(status),
		Error:         ns(errMsg),
		StartedAt:     parseTime(startedAt).UTC(),
		FinishedAt:    parseTimePtr(ns(finishedAt)),
	}, nil
}
