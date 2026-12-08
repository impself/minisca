import java.io.File;
import java.security.MessageDigest;
import java.sql.Connection;
import java.sql.Statement;
import javax.crypto.Cipher;
import javax.servlet.http.Cookie;
import javax.servlet.http.HttpServletRequest;
import javax.servlet.http.HttpServletResponse;

class OwaspTaintSamples {
    void sqliBad(HttpServletRequest req, Statement stmt) throws Exception {
        String user = req.getParameter("user");
        // ruleid: minisca.java.taint.cwe89-sqli
        stmt.executeQuery("SELECT * FROM users WHERE name='" + user + "'");
    }

    void sqliSafe(HttpServletRequest req, Statement stmt) throws Exception {
        int id = Integer.parseInt(req.getParameter("id"));
        // ok: minisca.java.taint.cwe89-sqli
        stmt.executeQuery("SELECT * FROM users WHERE id=" + id);
    }

    void xssBad(HttpServletRequest req, HttpServletResponse resp) throws Exception {
        String name = req.getHeader("X-Name");
        // ruleid: minisca.java.taint.cwe79-xss
        resp.getWriter().write("Hello " + name);
    }

    void pathBad(HttpServletRequest req) {
        String f = req.getParameter("file");
        // ruleid: minisca.java.taint.cwe22-pathtraver
        new File("/tmp", f);
    }

    void trustBoundaryBad(HttpServletRequest req) {
        String role = req.getParameter("role");
        // ruleid: minisca.java.taint.cwe501-trustbound
        req.getSession().setAttribute("role", role);
    }

    void cryptoAndCookie(HttpServletResponse resp) throws Exception {
        // ruleid: minisca.java.owasp.cwe328-weak-hash
        MessageDigest.getInstance("MD5");
        // ok: minisca.java.owasp.cwe328-weak-hash
        MessageDigest.getInstance("SHA-256");

        // ruleid: minisca.java.owasp.cwe327-weak-crypto
        Cipher.getInstance("DES/CBC/PKCS5Padding");
        // ok: minisca.java.owasp.cwe327-weak-crypto
        Cipher.getInstance("AES/GCM/NoPadding");

        // ruleid: minisca.java.owasp.cwe614-insecure-cookie
        Cookie badCookie = new Cookie("sid", "v");
        badCookie.setSecure(false);
        resp.addCookie(badCookie);

        // ok: minisca.java.owasp.cwe614-insecure-cookie
        Cookie goodCookie = new Cookie("sid", "v");
        goodCookie.setSecure(true);
        resp.addCookie(goodCookie);

        // ruleid: minisca.java.owasp.cwe330-weak-random
        double r = Math.random();
    }
}
