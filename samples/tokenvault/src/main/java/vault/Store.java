package vault;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.logging.Logger;

/**
 * 令牌存储：内存 Map 为准，变更后整体落盘。
 *
 * 数据文件每行一条记录：名称与密文都经过简单转义，
 * 读取时按行还原，避免引入外部 JSON 依赖。
 */
public final class Store {

    private static final Logger LOG = Logger.getLogger(Store.class.getName());

    private final Path file;
    private final Map<String, String> entries = new ConcurrentHashMap<>();
    private final Crypto crypto = new Crypto();

    public Store(String dataFile) {
        this.file = Path.of(dataFile);
        load();
    }

    /** 保存（或覆盖）一条令牌，返回是否新建。 */
    public boolean put(String name, String plaintext) {
        boolean created = entries.put(name, crypto.encrypt(plaintext)) == null;
        flush();
        return created;
    }

    /** 读取令牌；不存在时返回 null。 */
    public String get(String name) {
        String encoded = entries.get(name);
        return encoded == null ? null : crypto.decrypt(encoded);
    }

    /** 删除令牌；返回是否存在。 */
    public boolean delete(String name) {
        boolean removed = entries.remove(name) != null;
        if (removed) {
            flush();
        }
        return removed;
    }

    public java.util.Set<String> names() {
        return java.util.Collections.unmodifiableSet(entries.keySet());
    }

    /** 导出为单行字符串：name=base64,name=base64。 */
    public String exportAll() {
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, String> e : entries.entrySet()) {
            if (sb.length() > 0) {
                sb.append(',');
            }
            sb.append(escape(e.getKey())).append('=').append(e.getValue());
        }
        return sb.toString();
    }

    private void load() {
        if (!Files.exists(file)) {
            return;
        }
        try {
            for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                int eq = line.indexOf('=');
                if (eq <= 0) {
                    continue;
                }
                entries.put(unescape(line.substring(0, eq)), line.substring(eq + 1));
            }
        } catch (IOException e) {
            throw new UncheckedIOException("load vault data failed: " + file.toAbsolutePath(), e);
        }
    }

    private synchronized void flush() {
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, String> e : entries.entrySet()) {
            sb.append(escape(e.getKey())).append('=').append(e.getValue()).append('\n');
        }
        try {
            Files.writeString(file, sb.toString(), StandardCharsets.UTF_8);
        } catch (IOException e) {
            LOG.severe("flush vault data failed: " + e);
        }
    }

    /** 名称里最常见的分隔字符做百分号转义，其余字符保持原样。 */
    private static String escape(String s) {
        return s.replace("%", "%25").replace("=", "%3D").replace("\n", "%0A").replace(",", "%2C");
    }

    private static String unescape(String s) {
        return s.replace("%2C", ",").replace("%0A", "\n").replace("%3D", "=").replace("%25", "%");
    }
}
