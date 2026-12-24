import 'home_screen.dart';
import 'settings_screen.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  AppStorys.initialize(const String.fromEnvironment('APPSTORYS_APP_ID'), const String.fromEnvironment('APPSTORYS_ACCOUNT_ID'), '');
  runApp(MyApp());
}

class MyApp extends StatelessWidget {
  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      routes: {
        '/': (context) => HomeScreen(),
        '/settings': (context) => SettingsScreen(),
      },
    );
  }
}
