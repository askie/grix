import 'package:flutter_test/flutter_test.dart';
import 'package:grix/data/models/session_model.dart';
import 'package:grix/data/providers/im_service.dart';
import 'package:grix/modules/share_ingest/services/share_target_session_resolver.dart';

SessionModel _session({
  required String sessionId,
  String type = 'private',
  int peerType = 1,
  int updatedAt = 0,
  int lastMessageTime = 0,
}) {
  return SessionModel(
    sessionId: sessionId,
    type: type,
    peerType: peerType,
    updatedAt: updatedAt,
    lastMessageTime: lastMessageTime,
  );
}

void main() {
  test('returns every non-empty session newest first with type subtitles', () {
    final imService = ImService();
    final resolver = ShareTargetSessionResolver(imService: imService);
    final agent = _session(
      sessionId: 'agent',
      peerType: 2,
      updatedAt: 10,
      lastMessageTime: 300,
    );
    final group = _session(
      sessionId: 'group',
      type: 'group',
      peerType: 0,
      updatedAt: 200,
    );
    final human = _session(
      sessionId: 'human',
      peerType: 1,
      updatedAt: 50,
      lastMessageTime: 400,
    );
    imService.sessions.addAll([
      agent,
      _session(sessionId: '', peerType: 2, updatedAt: 1000),
      human,
      group,
      _session(sessionId: '   ', type: 'group', updatedAt: 2000),
    ]);

    final targets = resolver.recentShareTargets();

    expect(targets.map((session) => session.sessionId), [
      'human',
      'agent',
      'group',
    ]);
    expect(resolver.displaySubtitleKey(group), 'share_ingest_group_session');
    expect(
      resolver.displaySubtitleKey(agent),
      'share_ingest_agent_private_session',
    );
    expect(resolver.displaySubtitleKey(human), 'share_ingest_private_session');
  });

  test('applies the limit after filtering and sorting', () {
    final imService = ImService();
    final resolver = ShareTargetSessionResolver(imService: imService);
    imService.sessions.addAll([
      for (var i = 0; i <= 30; i++)
        _session(sessionId: 'session-$i', updatedAt: i),
      _session(sessionId: '', updatedAt: 1000),
    ]);

    final targets = resolver.recentShareTargets(limit: 30);

    expect(targets, hasLength(30));
    expect(targets.first.sessionId, 'session-30');
    expect(targets.last.sessionId, 'session-1');
    expect(
      targets.map((session) => session.sessionId),
      isNot(contains('session-0')),
    );
  });
}
