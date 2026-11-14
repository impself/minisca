package vault;

import org.junit.jupiter.api.Test;

import java.util.Set;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

class CryptoTest {

    @Test
    void encryptThenDecryptRestoresPlaintext() {
        Crypto crypto = new Crypto();
        String secret = "ghp_example_token_123";
        assertEquals(secret, crypto.decrypt(crypto.encrypt(secret)));
    }

    @Test
    void emptyStringRoundTrips() {
        Crypto crypto = new Crypto();
        assertEquals("", crypto.decrypt(crypto.encrypt("")));
    }
}

class StoreTest {

    @Test
    void putGetDeleteRoundTrip() throws Exception {
        Store store = new Store(java.nio.file.Files.createTempFile("vault", ".dat").toString());
        assertTrue(store.put("github", "token-1"));
        assertEquals("token-1", store.get("github"));
        assertTrue(store.delete("github"));
        assertNull(store.get("github"));
    }

    @Test
    void namesReflectsEntries() throws Exception {
        Store store = new Store(java.nio.file.Files.createTempFile("vault", ".dat").toString());
        store.put("a", "x");
        store.put("b", "y");
        assertEquals(Set.of("a", "b"), store.names());
    }
}
