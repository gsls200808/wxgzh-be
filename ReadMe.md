# 项目运行

## 直接运行

下载golang1.20

```
https://golang.google.cn/dl/go1.20.5.windows-amd64.msi
```

设置环境变量

```
go env -w GOPROXY=https://goproxy.cn,direct
go env -w GO111MODULE=on
```

下载go mod

```
cd /path/to/project
go mod download
```

运行

```
cd src
go build main.go
```

## 多版本编译后运行

下载gox

```
go get github.com/mitchellh/gox
```

或者

```
go install github.com/mitchellh/gox@latest
```

直接编译20多个版本

```
cd src
gox
```

编译win64和linux64

```
cd src
gox -osarch "windows/amd64 linux/amd64"
```

编译win64和linux64 armhf arm64

```
cd src
gox -osarch "windows/amd64 linux/amd64 linux/arm linux/arm64"
```

运行方式

windows下双击，linux下 chmod +x 文件名，然后执行./文件名

注意：configs目录需要和可执行文件名在同一目录下，否则无法读取配置


