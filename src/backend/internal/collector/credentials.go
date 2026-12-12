package collector

import (
	"github.com/jeffhou369/wurzburg/backend/internal/crypto"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

// EncryptedCredentials 是資料庫儲存的 SNMP 機敏欄位。
type EncryptedCredentials struct {
	Community string
	AuthPass  string
	PrivPass  string
}

// Resolve 只解密這次 SNMP 版本會使用的欄位；失敗時不交付部分解密的結果。
func (e EncryptedCredentials) Resolve(c *crypto.Cipher, in interfaces.VRFReadInput) (interfaces.VRFReadInput, error) {
	if in.SNMPVersion == "v2c" {
		community, err := decryptCredential(c, e.Community)
		if err != nil {
			return in, err
		}
		in.SNMPCommunity = community
		return in, nil
	}

	// 與採集器一致：v3 未提供密碼時可以不使用驗證或加密；舊協定名稱會使用預設協定。
	authPass, err := decryptCredential(c, e.AuthPass)
	if err != nil {
		return in, err
	}
	privPass, err := decryptCredential(c, e.PrivPass)
	if err != nil {
		return in, err
	}
	in.V3AuthPass, in.V3PrivPass = authPass, privPass
	return in, nil
}

func decryptCredential(c *crypto.Cipher, encrypted string) (string, error) {
	if encrypted == "" {
		return "", nil
	}
	if c == nil {
		return "", &interfaces.CollectError{
			Class:   interfaces.ErrClassAuthFailed,
			Summary: "無法解密 SNMP 機敏資料：加密處理器未初始化",
		}
	}
	plain, err := c.Decrypt(encrypted)
	if err != nil || plain == "" {
		// 底層解碼錯誤可能含有密文片段，不帶入回應或輪詢紀錄。
		return "", &interfaces.CollectError{
			Class:   interfaces.ErrClassAuthFailed,
			Summary: "無法解密 SNMP 機敏資料，請檢查金鑰或重新儲存憑證",
		}
	}
	return plain, nil
}
