package store

import (
	"database/sql"
	"errors"
)

// 静态 IP 断网恢复快照。
//
// 重建带静态 IP 的容器时，必须先把它从网络断开才能让新容器绑同一地址。
// 断开后到重新接入之间如果进程退出，旧的备份容器会「活着但没网络」。
// 因此断开前把端点快照落库，启动对账（以及回滚）读它把地址接回去。

// SaveNetworkStash 写入（或覆盖）某容器的断网快照。
func (s *Store) SaveNetworkStash(containerName, payload string) error {
	_, err := s.db.Exec(
		`INSERT INTO container_network_stash (container_name, payload, created_at) VALUES (?,?,?)
		 ON CONFLICT(container_name) DO UPDATE SET payload=excluded.payload, created_at=excluded.created_at`,
		containerName, payload, nowStr())
	return err
}

// LoadNetworkStash 读取某容器的断网快照；不存在时返回 ok=false。
func (s *Store) LoadNetworkStash(containerName string) (string, bool, error) {
	var payload string
	err := s.db.QueryRow(
		`SELECT payload FROM container_network_stash WHERE container_name = ?`, containerName).Scan(&payload)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return payload, true, nil
}

// ClearNetworkStash 删除断网快照；更新成功、回滚完成或放弃恢复时都要清掉，
// 避免陈旧快照在之后的某次回滚里把旧地址接到不该接的网络。
func (s *Store) ClearNetworkStash(containerName string) error {
	_, err := s.db.Exec(`DELETE FROM container_network_stash WHERE container_name = ?`, containerName)
	return err
}
