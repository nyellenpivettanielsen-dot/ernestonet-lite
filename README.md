# ErnestoNet Lite

Portal de internet paga (Pix) para MikroTik, **tudo dentro do próprio roteador**: um único binário Go
(só biblioteca padrão), sem banco externo, sem pendrive, sem VPS.

## O que faz

- Cliente se cadastra (nome, telefone, e-mail, usuário, senha) e entra.
- Cada conta começa com **1 aparelho autorizado**. Um terceiro pode ser solicitado pelo cliente e só recebe internet após aprovação do administrador; o teto é **3**.
- O portal pode guardar um identificador do navegador para facilitar o cadastro, mas ele não concede autorização: cada MAC novo é tratado como um aparelho novo e precisa caber no limite ou aguardar aprovação. O MAC observado pelo MikroTik é a identidade usada para liberar/bloquear o acesso.
- Paga **R$ 15,00 por 30 dias** (editável no painel) via **Pix Mercado Pago**.
- O acesso só é liberado quando **o servidor confirma** o pagamento na API do Mercado Pago (valor, referência e moeda conferidos). Não usa webhook: o roteador é quem consulta, então CGNAT não atrapalha.
- Painel admin (só pela rede interna): ver clientes e aparelhos, **ver dispositivos conectados em tempo real** (usuário, MAC, IP, nome anunciado pelo aparelho, tempo conectado e situação do pagamento), **bloquear/liberar**, remover aparelho, dar dias de cortesia, cortar acesso, trocar senha de cliente, **trocar forma de pagamento / token / preço**, ver pagamentos, baixar backup.
- Cortesia de **10 minutos uma vez por dia por conta**, quando o cliente tenta gerar o Pix, usando a data de Brasília. Ela não altera nem renova a validade do plano pago.

## Como funciona (resumo)

```
celular → Hotspot MikroTik → (login.html redireciona) → portal no container 172.31.255.2:8080
portal HTTP :8080 (mantido) e HTTPS :8443 (opcional) → confirma Pix no Mercado Pago → cria ip-binding "bypassed" para os MACs da conta
a cada 30 s o serviço compara "quem deve ter internet" × "regras no roteador" e corrige (expira, bloqueia, restaura após reboot)
```

## Instalação (resumo)

1. Crie um repositório novo no GitHub com o conteúdo desta pasta (na raiz). O workflow `build.yml` roda `go vet`, `go test`, compila para ARMv5 e publica `ghcr.io/SEU_USUARIO/ernestonet-lite:latest`. Depois, em *Packages → ernestonet-lite → Settings*, deixe o pacote **Public** (o roteador baixa sem login).
2. Faça backup do roteador e siga `routeros/instalar.rsc` **bloco por bloco**.
3. Abra `http://172.31.255.2:8080/admin` (da LAN), entre com `ADMIN_USER`/`ADMIN_PASS`, escolha *Mercado Pago*, cole o **Access Token de produção**, clique em *Testar conexão* e *Salvar*.
4. **Teste real:** crie uma conta, ajuste o preço para R$ 1,00, pague, confirme a liberação, depois reinicie o roteador e confirme que continua liberado. Volte o preço.

## Testar no computador (sem roteador nem dinheiro)

```
ADMIN_PASS=senhaadmin123 SECRET_KEY=uma-chave-longa-aleatoria-123 DATA_DIR=./data ADMIN_CIDRS=127.0.0.0/8 go run .
```
Sem `ROUTER_URL`, ele usa um roteador e um gateway **falsos** (o Pix "aprova" em 6 s). No painel, escolha "Teste". O cabeçalho `X-Dev-Mac` simula aparelhos diferentes.

## Variáveis de ambiente

| Variável | Padrão | Obs. |
|---|---|---|
| `ADMIN_PASS` | — | **obrigatória**, 10+ caracteres |
| `SECRET_KEY` | — | **obrigatória**, 16+ caracteres; cifra o token do gateway no disco |
| `ROUTER_URL` / `ROUTER_USER` / `ROUTER_PASS` | — / `ernesto-api` / — | vazio = modo de teste |
| `ADMIN_USER` | `ernesto` | |
| `ADMIN_CIDRS` | `192.168.88.0/24` | quem pode abrir o painel |
| `PRICE_CENTS` / `PLAN_DAYS` | `1500` / `30` | valores iniciais (o preço depois muda no painel) |
| `MAX_DEVICES` | `3` | teto absoluto de aparelhos; novas contas começam com limite 1, ajustável pelo administrador |
| `PAY_WINDOW_MIN` / `PAY_WINDOW_COOLDOWN_MIN` | `10` / `360` | Mantidas por compatibilidade; a cortesia atual é 10 min por conta/dia de Brasília. |
| `DATA_DIR` | `/data` | onde fica `state.json` |
| `TLS_ADDR` | `:8443` | endereço/porta HTTPS adicional |
| `TLS_CERT_FILE` / `TLS_KEY_FILE` | vazio / vazio | caminhos do certificado e da chave PEM; devem ser definidos juntos. Ex.: `/data/tls.crt` e `/data/tls.key`. Se ambos ficarem vazios, HTTPS fica desligado e HTTP :8080 continua igual. |

## Backup e restauração

- Painel → **Baixar backup** (guarde fora do roteador; contém dados de clientes e hashes de senha — trate como sensível).
- Restaurar: pare o container, copie o arquivo para `DATA_DIR/state.json`, inicie. O token do gateway só abre com o **mesmo** `SECRET_KEY`; se mudar a chave, cole o token de novo no painel.
- O estado só é gravado quando algo muda (cadastro, pagamento, bloqueio…), o que poupa a memória flash.

## Adicionar outro gateway

Crie um arquivo com os 4 métodos da interface `Provider` (`provider.go`) e registre em `main()`:
`a.providers["efi"] = &Efi{...}`. Ele aparece sozinho na lista do painel. Cobranças já criadas continuam sendo
conferidas no provedor que as criou, mesmo se você trocar depois.

## Limites conhecidos (leia)

- **HTTPS opcional e paralelo.** Por padrão, o portal continua em HTTP na porta 8080. Quando `TLS_CERT_FILE` e `TLS_KEY_FILE` são configurados juntos, o mesmo aplicativo também atende HTTPS na porta 8443; a porta HTTP não é removida nem redirecionada automaticamente. Cookies de sessão recebem `Secure` somente nas conexões HTTPS. Para usar HTTPS, o certificado precisa corresponder ao nome DNS acessado e a autoridade certificadora local precisa ser confiada nos aparelhos. Não habilite o redirecionamento do Hotspot antes de testar o HTTPS. Enquanto o HTTP permanecer acessível, ele não protege senhas em trânsito; use-o apenas como compatibilidade durante a migração.
- **Identificação do aparelho:** o identificador do navegador não substitui o MAC e não transfere autorização. Se o MAC mudar (inclusive por MAC privado/aleatório), o novo MAC precisa ser cadastrado e aprovado conforme o limite. Isso evita que um identificador enviado pelo próprio cliente seja usado para clonar a autorização. MAC pode ser clonado por quem souber.
- A tela de conectados usa as sessões ativas do Hotspot. O nome do aparelho só aparece quando o cliente o anuncia na concessão DHCP; caso contrário, será mostrado "Nome não informado pelo aparelho".
- **Estorno/chargeback** depois de aprovado **não** é detectado: confira no painel do Mercado Pago e corte o acesso no painel.
- **Sem recuperação automática de senha** (e-mail/SMS): o admin troca a senha pelo painel.
- **Uma instância, um roteador:** se o roteador queimar, a restauração depende do backup que você baixou.
- Pix gerado e pago depois de 26 h não é mais conferido.
- Código **não compilado nem testado no hardware** pelo autor desta versão. O CI do GitHub compila e roda os testes; o teste real no E50UG é seu (passo 4).
