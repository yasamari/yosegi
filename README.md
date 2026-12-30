# yosegi

ニコニコ実況 過去ログ API (`https://jikkyo.tsukumijima.net/`) 互換の多局コメントマージサーバーです。  
[KonomiTV](https://github.com/tsukumijima/KonomiTV) などの録画再生クライアントから URL を差し替えるだけで、しょぼいカレンダー API を用いて同一アニメ・同一話数の他局放送（TOKYO MX や BS11 など、再放送時は初回本放送も含む）のコメントを自動マージして返却します。

## 主な特徴

- **過去ログ API 完全互換**: `GET /api/kakolog/{jk_id}?starttime=...&endtime=...&format={json|xml}` に対応。アニメ以外の番組や外部 API 障害時は上流をそのままパススルーします。
- **しょぼいカレンダー連携**: 録画マージン込みの時刻範囲から対象番組 `(TID, Count)` を特定し、他局の同一話数（デフォルトで同クール＋初回本放送、有料局は除外）の過去ログを並列取得・統合します。
- **テンプレコメント＆録画チャプターによるパート別タイミング補正**: ニコニコ実況のテンプレコメント（`A`, `B`, `C`, `OP`, `ED`, `はじまた` 等）のピークを検出し、局ごとの CM 尺の違いをパート単位（区分的シフト＋余剰 CM クリップ）で自動補正します。録画ディレクトリの `.program.txt` / `.chapter.txt`（Amatsukaze 出力）を指定すると、録画局側のコメントが 0 件の番組でも実チャプター境界に合わせて補正できます。さらに同一チャンネル過去放送リレー・コメント勢い相互相関・放送開始時刻差へ段階的にフォールバックします。
- **永続キャッシュ & 上流負荷対策**: `bbolt` + gzip 圧縮による永続キャッシュ、`singleflight` による重複リクエスト統合、同時接続数制限とタイムアウト制御（KonomiTV の 30 秒タイムアウト内での応答）を備えています。
- **Nix Flake & NixOS モジュール**: `nix develop` で開発環境を管理し、`nixosModules.yosegi` でハードニング済み systemd サービスとしてデプロイできます。

## KonomiTV との連携

KonomiTV の `server/app/utils/JikkyoClient.py` 内の過去ログ API の URL (`https://jikkyo.tsukumijima.net`) を、`yosegi` のアドレス（例: `http://127.0.0.1:8080`）に置換するだけで動作します。

## NixOS でのデプロイ

`flake.nix` の `inputs` に本リポジトリを追加し、`nixosModules.default`（または `nixosModules.yosegi`）をインポートします。

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    yosegi.url = "github:yasamari/yosegi";
  };

  outputs = { self, nixpkgs, yosegi, ... }: {
    nixosConfigurations.myhost = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        yosegi.nixosModules.default
        {
          services.yosegi = {
            enable = true;
            listenAddress = "127.0.0.1:8080";
            settings = {
              merge = {
                broadcast_scope = "include_first_run"; # same_cour | include_first_run | all
                max_source_broadcasts = 4;
              };
            };
          };
        }
      ];
    };
  };
}
```

設定項目の詳細は [`config.example.toml`](./config.example.toml) を参照してください。

## 開発・テスト

```bash
# 開発シェルに入る
nix develop

# テスト実行
CGO_ENABLED=1 go test -race ./...

# ローカル起動（デバッグエンドポイント有効化）
go run ./cmd/yosegi -listen 127.0.0.1:8080 -debug-endpoint

# Nix パッケージビルド & チェック
nix build
nix flake check
```

デバッグエンドポイントを有効にすると、`GET /api/debug/merge/{jk_id}?starttime=...&endtime=...` で番組特定結果・マージ元チャンネル・検出された `A`/`B`/`C` アンカーとシフト量を確認できます。
