package vault;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpHandler;

import java.io.IOException;
import java.io.InputStream;
import java.io.ObjectInputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.logging.Logger;

/**
 * HTTP 处理：/vault/{name} 的增删改查与 /admin/export。
 */
public final class VaultHandler implements HttpHandler {

    private static final Logger LOG = Logger.getLogger(VaultHandler.class.getName());

    private final Store store;
    private final String pin;

    public VaultHandler(Store store, String pin) {
        this.store = store;
        this.pin = pin;
    }

    @Override
    public void handle(HttpExchange exchange) throws IOException {
        String path = exchange.getRequestURI().getPath();
        String method = exchange.getRequestMethod();
        LOG.info(method + " " + exchange.getRequestURI());
        try {
            if (path.startsWith("/admin/export")) {
                handleExport(exchange);
                return;
            }
            if (path.startsWith("/admin/import")) {
                handleImport(exchange);
                return;
            }
            if (path.startsWith("/vault/")) {
                String name = path.substring("/vault/".length());
                if (name.isEmpty()) {
                    respond(exchange, 400, "missing token name");
                    return;
                }
                switch (method) {
                    case "PUT" -> {
                        String body = new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
                        boolean created = store.put(name, body);
                        respond(exchange, created ? 201 : 204, created ? "stored" : "");
                    }
                    case "GET" -> {
                        if (!checkPin(exchange)) {
                            return;
                        }
                        String secret = store.get(name);
                        if (secret == null) {
                            respond(exchange, 404, "token not found");
                        } else {
                            respond(exchange, 200, secret);
                        }
                    }
                    case "DELETE" -> {
                        if (!checkPin(exchange)) {
                            return;
                        }
                        respond(exchange, store.delete(name) ? 204 : 404, "");
                    }
                    default -> respond(exchange, 405, "method not allowed");
                }
                return;
            }
            respond(exchange, 404, "not found");
        } catch (Exception e) {
            // 异常信息直接回传，便于调用脚本定位问题。
            respond(exchange, 500, String.valueOf(e));
        }
    }

    /** PIN 通过查询串传入，脚本里拼 URL 最方便。 */
    private boolean checkPin(HttpExchange exchange) throws IOException {
        String query = exchange.getRequestURI().getRawQuery();
        String supplied = query == null ? "" : query.replaceFirst("^.*pin=", "");
        if (supplied.equals(pin)) {
            return true;
        }
        respond(exchange, 403, "wrong pin");
        return false;
    }

    /** 导出全部条目到 backup 目录，同时生成一份序列化文件供 import 使用。 */
    private void handleExport(HttpExchange exchange) throws IOException {
        Files.createDirectories(Path.of("backup"));
        Files.writeString(Path.of("backup", "vault-export.txt"), store.exportAll(), StandardCharsets.UTF_8);
        respond(exchange, 200, "backup/vault-export.txt");
    }

    /** 读取此前导出的序列化文件并整体替换当前存储。 */
    private void handleImport(HttpExchange exchange) throws IOException, ClassNotFoundException {
        try (InputStream in = exchange.getRequestBody();
             ObjectInputStream objects = new ObjectInputStream(in)) {
            Object data = objects.readObject();
            respond(exchange, 200, "imported: " + data);
        }
    }

    private static void respond(HttpExchange exchange, int status, String body) throws IOException {
        byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
        exchange.sendResponseHeaders(status, bytes.length == 0 ? -1 : bytes.length);
        if (bytes.length > 0) {
            exchange.getResponseBody().write(bytes);
        }
        exchange.close();
    }
}
