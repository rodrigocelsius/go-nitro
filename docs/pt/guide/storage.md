# Armazenamento

`github.com/rodrigocelsius/go-nitro/storage/v2` põe o armazenamento de objetos atrás de uma interface,
`storage.Store`: buckets de objetos por chave, lidos pelo app ou entregues ao cliente como links que expiram.

| Driver | Módulo | Quando |
|--------|--------|--------|
| `storage.NewDisk(raiz, baseURL, segredo)` | `storage/v2` (só biblioteca padrão) | Um servidor: uma pasta por bucket num volume, sem processo extra |
| `s3.New(s3.Config{…})` | `storage/s3/v2` (minio-go) | AWS S3, Cloudflare R2, Backblaze B2, MinIO |

```go
st := storage.MustDisk("/data/objetos", "https://api.exemplo.com/arquivos", os.Getenv("IDENTITY_SECRET"))
_ = st.EnsureBucket(ctx, "tenant-1")
_, err := st.Put(ctx, "tenant-1", "fotos/a.jpg", r, tamanho, storage.PutOptions{ContentType: "image/jpeg"})
link, err := st.URL(ctx, "tenant-1", "fotos/a.jpg", 15*time.Minute)
```

No disco, a gravação é atômica (arquivo temporário + rename) e a chave não sai do bucket (`storage.ValidKey`). Os links
levam validade e assinatura HMAC; sirva-os com uma rota que manda o arquivo direto do disco:

```go
app.Get("/arquivos/:bucket/*key", func(c *nitro.Ctx) error {
    f, err := st.Resolve(c.Param("bucket"), c.Param("key"), c.Query("exp"), c.Query("sig"))
    if err != nil {
        return nitro.Err(404, "NAO_ENCONTRADO", "Não encontrado.")
    }
    if f.ContentType != "" {
        c.SetHeader("Content-Type", f.ContentType)
    }
    return c.SendFile(f.Path)
})
```

Faça cópia do volume junto com o banco (ou `rclone`/`restic` para outro provedor). Migrar para S3 depois só troca o
driver: copie os objetos com `List` + `Get` + `Put`.
