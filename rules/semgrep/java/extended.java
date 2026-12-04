import com.sun.net.httpserver.HttpExchange;
import java.io.File;
import java.io.PrintWriter;
import java.net.URI;
import java.net.URL;
import java.net.http.HttpRequest;
import java.nio.file.Paths;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.sql.Statement;
import java.util.Random;
import javax.crypto.Cipher;
import javax.crypto.spec.IvParameterSpec;
import javax.net.ssl.HttpsURLConnection;
import javax.xml.parsers.DocumentBuilderFactory;

public class ExtendedSample {
    void demo(
        Statement stmt,
        String userInput,
        String expectedToken,
        String supplied,
        HttpExchange ex,
        PrintWriter out,
        byte[] iv,
        byte[] body,
        HttpsURLConnection conn
    ) throws Exception {
        // ruleid: minisca.java.cwe78-runtime-exec
        Runtime.getRuntime().exec(userInput);

        // ruleid: minisca.java.cwe89-jdbc-sql-concat
        stmt.executeQuery("SELECT * FROM tokens WHERE id = " + userInput);
        // ok: minisca.java.cwe89-jdbc-sql-concat
        stmt.executeQuery("SELECT 1");

        // ruleid: minisca.java.cwe22-file-path-dynamic
        new File("/srv/vault", userInput);
        // ok: minisca.java.cwe22-file-path-dynamic
        Paths.get("/srv/vault", "readme.txt");

        // ruleid: minisca.java.cwe918-url-open-connection
        new URL(userInput).openConnection();
        // ok: minisca.java.cwe918-url-open-connection
        HttpRequest.newBuilder(URI.create("https://example.com/health"));

        // ruleid: minisca.java.cwe611-xxe-xml-factory
        DocumentBuilderFactory.newInstance();

        // ruleid: minisca.java.cwe327-weak-sha1-des
        MessageDigest.getInstance("SHA-1");
        // ok: minisca.java.cwe327-weak-sha1-des
        MessageDigest.getInstance("SHA-256");

        // ruleid: minisca.java.cwe330-java-util-random
        new Random();
        // ok: minisca.java.cwe330-java-util-random
        new SecureRandom();

        // ruleid: minisca.java.cwe329-static-iv
        new IvParameterSpec(iv);

        // ruleid: minisca.java.cwe208-string-equals-secret
        if (expectedToken.equals(supplied)) {
            // ruleid: minisca.java.cwe532-stdout-logging
            System.out.println(supplied);
        }
        // ok: minisca.java.cwe532-stdout-logging
        System.out.println("ok");

        // ruleid: minisca.java.cwe79-response-write-dynamic
        ex.getResponseBody().write(body);
        // ok: minisca.java.cwe79-response-write-dynamic
        out.println("static");

        // ruleid: minisca.java.cwe295-insecure-hostname-verifier
        conn.setHostnameVerifier((h, s) -> true);

        // ruleid: minisca.java.cwe470-dynamic-class-forname
        Class.forName(userInput);
        // ok: minisca.java.cwe470-dynamic-class-forname
        Class.forName("java.lang.String");
        Cipher.getInstance("AES/GCM/NoPadding");
    }
}
