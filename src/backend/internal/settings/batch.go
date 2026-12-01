package settings

import (
	"context"
	"errors"
	"sort"

	"github.com/jeffhou369/wurzburg/backend/internal/sqlutil"
)

// SetMany 以同一筆交易儲存一組非機敏設定，任何一項失敗皆回滾。
func (s *Store) SetMany(ctx context.Context, values map[string]string) error {
	return s.SetManyWithSecrets(ctx, values, nil)
}

// SetManyWithSecrets 將一般值與加密後的機敏值一起提交。未傳入的設定保留原值。
func (s *Store) SetManyWithSecrets(ctx context.Context, values, secrets map[string]string) error {
	if s.db == nil {
		return errors.New("資料庫未連線，無法儲存設定")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	for key := range secrets {
		if _, exists := values[key]; exists {
			return errors.New("設定同時被指定為一般值與機敏值")
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value, secret := secrets[key]
		if secret {
			if s.cipher == nil {
				return errors.New("尚未設定加密金鑰")
			}
			value, err = s.cipher.Encrypt(value)
			if err != nil {
				return err
			}
		} else {
			value = values[key]
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (setting_key, setting_value, is_secret, updated_at) VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE setting_value = VALUES(setting_value), is_secret = VALUES(is_secret), updated_at = VALUES(updated_at)`, key, value, secret, s.clock.Now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReadValues 以同一次查詢取得連線設定快照，機敏值解密供後端用戶端使用。呼叫端不得輸出整份快照。
func (s *Store) ReadValues(ctx context.Context, keys ...string) (map[string]string, error) {
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		value, exists := s.defaults[key]
		if !exists {
			value = Defaults[key]
		}
		values[key] = value
	}
	if s.db == nil {
		return nil, errors.New("資料庫未連線，無法讀取設定")
	}
	if len(keys) == 0 {
		return values, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT setting_key, setting_value, is_secret FROM settings WHERE setting_key IN (`+sqlutil.Placeholders(len(keys))+`)`, sqlutil.Args(keys)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, value string
		var secret bool
		if err := rows.Scan(&key, &value, &secret); err != nil {
			return nil, err
		}
		if secret {
			if s.cipher == nil {
				return nil, errors.New("尚未設定解密金鑰")
			}
			value, err = s.cipher.Decrypt(value)
			if err != nil {
				return nil, err
			}
		}
		values[key] = value
	}
	return values, rows.Err()
}
