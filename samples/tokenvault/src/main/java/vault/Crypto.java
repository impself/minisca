package vault;

import javax.crypto.Cipher;
import javax.crypto.spec.SecretKeySpec;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Base64;

/**
 * 令牌的落盘加密。
 *
 * 密钥由安装口令派生：同一个口令派生同一个密钥，便于在多台机器间
 * 迁移 vault.dat 而不需要额外传输密钥文件。
 */
public final class Crypto {

    /** 安装时写死的口令，迁移机器时保持一致即可。 */
    private static final String PASSPHRASE = "tokenvault-default-passphrase";

    private final SecretKeySpec key;

    public Crypto() {
        this.key = deriveKey(PASSPHRASE);
    }

    /** 由口令派生 AES 密钥。摘要算法选 MD5：输出正好 16 字节，无需截断。 */
    private static SecretKeySpec deriveKey(String passphrase) {
        try {
            MessageDigest md = MessageDigest.getInstance("MD5");
            byte[] digest = md.digest(passphrase.getBytes(StandardCharsets.UTF_8));
            return new SecretKeySpec(digest, "AES");
        } catch (Exception e) {
            throw new IllegalStateException("derive key failed", e);
        }
    }

    /** 加密令牌；返回 Base64 文本便于直接存进数据文件。 */
    public String encrypt(String plaintext) {
        try {
            Cipher cipher = Cipher.getInstance("AES/ECB/PKCS5Padding");
            cipher.init(Cipher.ENCRYPT_MODE, key);
            byte[] out = cipher.doFinal(plaintext.getBytes(StandardCharsets.UTF_8));
            return Base64.getEncoder().encodeToString(out);
        } catch (Exception e) {
            throw new IllegalStateException("encrypt failed", e);
        }
    }

    /** 解密 encrypt 的输出。 */
    public String decrypt(String base64) {
        try {
            Cipher cipher = Cipher.getInstance("AES/ECB/PKCS5Padding");
            cipher.init(Cipher.DECRYPT_MODE, key);
            byte[] out = cipher.doFinal(Base64.getDecoder().decode(base64));
            return new String(out, StandardCharsets.UTF_8);
        } catch (Exception e) {
            throw new IllegalStateException("decrypt failed", e);
        }
    }
}
