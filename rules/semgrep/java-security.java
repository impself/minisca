package demo;

import javax.crypto.Cipher;
import java.io.InputStream;
import java.io.ObjectInputStream;
import java.security.MessageDigest;

public class SecuritySamples {
    // ruleid: minisca.java.cwe798-hardcoded-passphrase
    private static final String PASSPHRASE = "default-passphrase";
    // ok: minisca.java.cwe798-hardcoded-passphrase
    private static final String LABEL = "token";

    public void checkCrypto() throws Exception {
        // ruleid: minisca.java.cwe327-md5-digest
        MessageDigest.getInstance("MD5");
        // ok: minisca.java.cwe327-md5-digest
        MessageDigest.getInstance("SHA-256");

        // ruleid: minisca.java.cwe327-aes-ecb
        Cipher.getInstance("AES/ECB/PKCS5Padding");
        // ok: minisca.java.cwe327-aes-ecb
        Cipher.getInstance("AES/GCM/NoPadding");
    }

    public Object load(InputStream in) throws Exception {
        ObjectInputStream ois = new ObjectInputStream(in);
        // ruleid: minisca.java.cwe502-object-input-stream
        return ois.readObject();
    }

    public Object loadTry(InputStream in) throws Exception {
        try (ObjectInputStream objects = new ObjectInputStream(in)) {
            // ruleid: minisca.java.cwe502-object-input-stream
            return objects.readObject();
        }
    }

    public String safeLoad(String s) {
        // ok: minisca.java.cwe502-object-input-stream
        return s.trim();
    }
}
