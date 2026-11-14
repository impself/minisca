package vault;

import com.sun.net.httpserver.HttpServer;

import java.net.InetSocketAddress;
import java.util.logging.Logger;

/**
 * tokenvault 入口：装配 HTTP 服务。
 *
 * 默认只监听本机地址；远程访问应放在 VPN 或反向代理之后。
 */
public final class Main {

    private static final Logger LOG = Logger.getLogger(Main.class.getName());

    public static void main(String[] args) throws Exception {
        int port = Integer.parseInt(System.getenv().getOrDefault("VAULT_PORT", "8933"));
        String pin = System.getenv().getOrDefault("VAULT_PIN", "123456");
        String dataFile = System.getenv().getOrDefault("VAULT_DATA", "vault.dat");

        Store store = new Store(dataFile);
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", port), 0);
        server.createContext("/", new VaultHandler(store, pin));
        server.start();
        LOG.info("tokenvault listening on 127.0.0.1:" + port);
    }

    private Main() {
    }
}
