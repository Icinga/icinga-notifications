# These variables follow the naming convention from the GNU Make documentation
# but their defaults correspond to the rest of the code (note that changing
# libexecdir here wouldn't affect the default path for the channel plugin
# directory used by the daemon for example).
#
# https://www.gnu.org/software/make/manual/html_node/Directory-Variables.html
prefix     ?= /usr
sbindir    ?= $(prefix)/sbin
libexecdir ?= $(prefix)/libexec
datadir    ?= $(prefix)/share
sysconfdir ?= /etc
builddir   ?= build

all: pkg = github.com/icinga/icinga-notifications/internal
all:
	mkdir -p $(builddir)/channels
	go build \
		-o $(builddir)/ \
		-trimpath \
		-ldflags "-X '$(pkg).LibExecDir=$(libexecdir)' -X '$(pkg).SysConfDir=$(sysconfdir)'" \
		./cmd/icinga-notifications
	go build -o $(builddir)/ -trimpath ./cmd/channel-wrapper
	go build \
		-o $(builddir)/channels \
		-trimpath \
		$$(go list ./cmd/channels/... | grep -v '/sleep$$')

test:
	go test ./...

install:
	@# config
	install -d $(DESTDIR)$(sysconfdir)/icinga-notifications
	install -m644 config.example.yml $(DESTDIR)$(sysconfdir)/icinga-notifications/config.yml
	@# dameon
	install -D $(builddir)/icinga-notifications $(DESTDIR)$(sbindir)/icinga-notifications
	@# channel wrapper
	install -D $(builddir)/channel-wrapper $(DESTDIR)$(libexecdir)/icinga-notifications/channel-wrapper
	@# channels
	install -d $(DESTDIR)$(libexecdir)/icinga-notifications/channels
	install $(builddir)/channels/* $(DESTDIR)$(libexecdir)/icinga-notifications/channels/
	@# database schema
	install -d $(DESTDIR)$(datadir)/icinga-notifications
	cp -rv --no-dereference schema $(DESTDIR)$(datadir)/icinga-notifications
	@# chmod ensures consistent permissions when cp is called with umask != 022
	chmod -R u=rwX,go=rX $(DESTDIR)$(datadir)/icinga-notifications/schema

clean:
	rm -rf $(builddir)

.PHONY: all test install clean
