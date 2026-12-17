# ErnestoNet Lite — configuração do MikroTik (RouterOS 7)
#
# NÃO rode este arquivo inteiro de uma vez. Cole UM BLOCO por vez no Terminal do
# WinBox, troque os TROQUE_..., e confira cada resultado antes do próximo.
# Estes comandos NÃO foram testados no seu equipamento: se algum reclamar de
# parâmetro, use TAB / "?" no terminal para ver a sintaxe da sua versão.
#
# PRÉ-REQUISITOS (faça antes):
#  - Internet funcionando (WAN com IP/rota/DNS) e lista de interfaces "WAN" com a ether1.
#  - Backup antes de mexer:   /system backup save name=antes-ernestonet
#  - Pacote "container" instalado e Device Mode liberado (bloco 0).

# ---------------------------------------------------------------- 0. Container
# Libera o recurso de container. O roteador pede uma confirmação física
# (botão reset ou desligar/ligar da tomada, conforme ele instruir em até 5 min).
/system/device-mode/update container=yes

# ---------------------------------------------------------------- 1. Rede privada do container
/interface veth add name=veth-ernesto address=172.31.255.2/29 gateway=172.31.255.1
/interface bridge add name=br-ernesto
/ip address add address=172.31.255.1/29 interface=br-ernesto comment=ernestonet
/interface bridge port add bridge=br-ernesto interface=veth-ernesto

# ---------------------------------------------------------------- 2. Firewall
# Container sai para a internet (consultar o Mercado Pago):
/ip firewall nat add chain=srcnat action=masquerade src-address=172.31.255.0/29 out-interface-list=WAN comment=ernestonet
# Container fala com a API do roteador (só ele, só a porta 80, só nessa rede):
/ip firewall filter add chain=input action=accept protocol=tcp src-address=172.31.255.2 dst-address=172.31.255.1 dst-port=80 place-before=0 comment=ernestonet

# ---------------------------------------------------------------- 3. Usuário da API (só para o container)
# Dê uma senha forte e anote: é a mesma que vai em ROUTER_PASS no bloco 5.
/user group add name=ernesto-api policy=read,write,rest-api
/user add name=ernesto-api group=ernesto-api password="TROQUE_SENHA_API" address=172.31.255.2/32
# Serviço HTTP do roteador: só aceita o container.
/ip service set www disabled=no address=172.31.255.2/32 port=80

# ---------------------------------------------------------------- 4. Hotspot
# Se ainda não existe Hotspot, rode o assistente na bridge da LAN (interativo):
#   /ip hotspot setup
# Depois:
/ip hotspot walled-garden ip add dst-address=172.31.255.2 action=accept comment=ernestonet
# Envie routeros/login.html para a pasta hotspot/ do roteador (WinBox > Files),
# SUBSTITUINDO o login.html que o assistente criou.
#
# Libere o SEU computador/celular de administrador sem passar pelo portal:
#   /ip hotspot ip-binding add mac-address=AA:BB:CC:DD:EE:FF type=bypassed comment=admin

# ---------------------------------------------------------------- 5. Container
/container config set registry-url=https://ghcr.io
/container envs add name=ernesto key=ROUTER_URL    value=http://172.31.255.1
/container envs add name=ernesto key=ROUTER_USER   value=ernesto-api
/container envs add name=ernesto key=ROUTER_PASS   value="TROQUE_SENHA_API"
/container envs add name=ernesto key=ADMIN_USER    value=ernesto
/container envs add name=ernesto key=ADMIN_PASS    value="TROQUE_SENHA_ADMIN_10+_CARACTERES"
/container envs add name=ernesto key=SECRET_KEY    value="TROQUE_TEXTO_ALEATORIO_32+_CARACTERES"
/container envs add name=ernesto key=ADMIN_CIDRS   value=192.168.88.0/24
# Ajuste o caminho abaixo conforme o disco que você usa (veja /disk print e /file print).
/container mounts add name=ernesto-data src=ernestonet/data dst=/data
/container add remote-image=ghcr.io/TROQUE_SEU_USUARIO_GITHUB/ernestonet-lite:latest \
    interface=veth-ernesto envlist=ernesto mounts=ernesto-data \
    root-dir=ernestonet/root dns=1.1.1.1 start-on-boot=yes logging=yes
# Aguarde status=stopped (imagem baixada e extraída), então:
/container start 0
/log print where message~"ErnestoNet"
